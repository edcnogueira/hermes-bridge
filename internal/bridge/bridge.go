package bridge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Runner func(ctx context.Context, name string, args ...string) error

type Options struct {
	DataDir        string
	FilesDir       string
	HermesBin      string
	NotifyTarget   string
	CommandTimeout time.Duration
	Run            Runner
}

type Bridge struct {
	opts    Options
	jobsDir string

	queue chan *pending

	qmu      sync.Mutex
	pending  map[string]*pending
	polling  int
	lastSeen time.Time

	jmu  sync.Mutex
	jobs map[string]Job
}

func New(opts Options) (*Bridge, error) {
	if opts.CommandTimeout <= 0 {
		opts.CommandTimeout = 25 * time.Second
	}
	if opts.Run == nil {
		opts.Run = execRun
	}
	b := &Bridge{
		opts:    opts,
		jobsDir: filepath.Join(opts.DataDir, "jobs"),
		queue:   make(chan *pending, queueSize),
		pending: map[string]*pending{},
		jobs:    map[string]Job{},
	}
	for _, dir := range []string{b.jobsDir, opts.FilesDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("failed to create %s: %w", dir, err)
		}
	}
	if err := b.loadJobs(); err != nil {
		return nil, err
	}
	return b, nil
}
