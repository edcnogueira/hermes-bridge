package bridge

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jamillosantos/logctx"
	"go.uber.org/zap"
)

const (
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
)

var (
	ErrUnknownJob = errors.New("unknown job")
	ErrBadName    = errors.New("not a plain file name")
)

type Job struct {
	ID         string     `json:"id"`
	Project    string     `json:"project"`
	Prompt     string     `json:"prompt"`
	State      string     `json:"state"`
	ExitStatus *int       `json:"exit_status"`
	Result     string     `json:"result"`
	Files      []string   `json:"files"`
	Pane       string     `json:"pane"`
	Cwd        string     `json:"cwd"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

func (b *Bridge) loadJobs() error {
	paths, err := filepath.Glob(filepath.Join(b.jobsDir, "*.json"))
	if err != nil {
		return err
	}
	for _, path := range paths {
		raw, err := os.ReadFile(path) //nolint:gosec
		if err != nil {
			return fmt.Errorf("failed to read job record: %w", err)
		}
		var job Job
		if err := json.Unmarshal(raw, &job); err != nil {
			return fmt.Errorf("failed to decode job record %s: %w", path, err)
		}
		b.jobs[job.ID] = job
	}
	return nil
}

func (b *Bridge) put(ctx context.Context, job Job) {
	b.jobs[job.ID] = job
	path := filepath.Join(b.jobsDir, job.ID+".json")
	raw, err := json.MarshalIndent(job, "", "  ")
	if err == nil {
		err = os.WriteFile(path+".tmp", raw, 0o600)
	}
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		logctx.Error(ctx, "failed to persist job record", zap.String("job", job.ID), zap.Error(err))
	}
}

func (b *Bridge) startJob(ctx context.Context, id, project, prompt, pane, cwd string) {
	b.jmu.Lock()
	defer b.jmu.Unlock()
	b.put(ctx, Job{
		ID: id, Project: project, Prompt: prompt, Pane: pane, Cwd: cwd,
		State: StateRunning, Files: []string{}, StartedAt: time.Now(),
	})
}

func (b *Bridge) Job(id string) (Job, bool) {
	b.jmu.Lock()
	defer b.jmu.Unlock()
	job, ok := b.jobs[id]
	return job, ok
}

func (b *Bridge) RecentJobs(n int) []Job {
	b.jmu.Lock()
	jobs := make([]Job, 0, len(b.jobs))
	for _, job := range b.jobs {
		jobs = append(jobs, job)
	}
	b.jmu.Unlock()
	slices.SortFunc(jobs, func(x, y Job) int {
		return cmp.Or(y.StartedAt.Compare(x.StartedAt), cmp.Compare(x.ID, y.ID))
	})
	return jobs[:min(n, len(jobs))]
}

func plainName(name string) bool {
	return name != "" && !strings.HasPrefix(name, ".") && !strings.ContainsAny(name, "/\\\x00")
}

func (b *Bridge) SaveFile(id, name string, content io.Reader) error {
	if !plainName(name) {
		return ErrBadName
	}

	if _, ok := b.Job(id); !ok {
		return ErrUnknownJob
	}
	dir := filepath.Join(b.opts.FilesDir, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return err
	}
	_, err = io.Copy(tmp, content)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(dir, name))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("failed to store upload: %w", err)
	}
	return nil
}

func (b *Bridge) FinishJob(ctx context.Context, id string, status int, result string, files []string) error {
	paths := make([]string, len(files))
	for i, name := range files {
		if !plainName(name) {
			return fmt.Errorf("%w: %q", ErrBadName, name)
		}
		paths[i] = filepath.Join(b.opts.FilesDir, id, name)
	}

	b.jmu.Lock()
	job, ok := b.jobs[id]
	if !ok || job.State != StateRunning {
		b.jmu.Unlock()
		if !ok {
			return ErrUnknownJob
		}
		return nil
	}
	now := time.Now()
	job.State = StateDone
	if status != 0 {
		job.State = StateFailed
	}
	job.ExitStatus, job.Result, job.Files, job.FinishedAt = &status, result, paths, &now
	b.put(ctx, job)
	b.jmu.Unlock()

	b.notify(ctx, job)
	return nil
}
