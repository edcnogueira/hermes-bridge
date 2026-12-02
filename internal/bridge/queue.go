package bridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	queueSize      = 64
	onlineWindow   = 45 * time.Second
	undeliveredTTL = 120 * time.Second
)

type Command struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type Result struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
}

type pending struct {
	cmd       Command
	queuedAt  time.Time
	delivered bool
	dropped   bool
	job       *Job
	result    chan Result
}

type OfflineError struct{ LastSeen time.Time }

func (e OfflineError) Error() string {
	last := "never"
	if !e.LastSeen.IsZero() {
		last = e.LastSeen.Format(time.RFC3339)
	}
	return "Mac offline (last seen " + last + "): nothing was sent"
}

func (b *Bridge) Mac() (online bool, lastSeen time.Time) {
	b.qmu.Lock()
	defer b.qmu.Unlock()
	return b.polling > 0 || (!b.lastSeen.IsZero() && time.Since(b.lastSeen) < onlineWindow), b.lastSeen
}

func (b *Bridge) pollEdge(delta int) {
	b.qmu.Lock()
	b.polling += delta
	b.lastSeen = time.Now()
	b.qmu.Unlock()
}

func (b *Bridge) Poll(ctx context.Context, wait time.Duration) (cmd Command, ok bool) {
	b.pollEdge(1)
	defer b.pollEdge(-1)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case p := <-b.queue:
			b.qmu.Lock()
			skip := p.dropped || time.Since(p.queuedAt) > undeliveredTTL
			if skip {
				delete(b.pending, p.cmd.ID)
			} else {
				p.delivered = true
			}
			b.qmu.Unlock()
			if !skip {
				return p.cmd, true
			}
		case <-timer.C:
			return Command{}, false
		case <-ctx.Done():
			return Command{}, false
		}
	}
}

func (b *Bridge) Answer(ctx context.Context, id string, res Result) bool {
	b.qmu.Lock()
	p := b.pending[id]
	ok := p != nil && p.delivered
	if ok {
		delete(b.pending, id)
	}
	b.qmu.Unlock()
	if !ok {
		return false
	}

	if p.job != nil && res.OK {
		var at struct {
			Pane string `json:"pane"`
			Cwd  string `json:"cwd"`
		}
		_ = json.Unmarshal(res.Result, &at)
		b.startJob(ctx, id, p.job.Project, p.job.Prompt, at.Pane, at.Cwd)
	}
	p.result <- res
	return true
}

func (b *Bridge) Send(ctx context.Context, token string, job *Job) (string, json.RawMessage, error) {
	if online, lastSeen := b.Mac(); !online {
		return "", nil, OfflineError{LastSeen: lastSeen}
	}
	p := &pending{
		cmd:      Command{ID: newID(), Token: token},
		queuedAt: time.Now(),
		job:      job,
		result:   make(chan Result, 1),
	}
	id := p.cmd.ID
	b.qmu.Lock()
	b.pending[id] = p
	b.qmu.Unlock()
	select {
	case b.queue <- p:
	default:
		b.qmu.Lock()
		delete(b.pending, id)
		b.qmu.Unlock()
		return "", nil, fmt.Errorf("command queue is full (%d waiting for the Mac): nothing was sent", queueSize)
	}

	timer := time.NewTimer(b.opts.CommandTimeout)
	defer timer.Stop()
	select {
	case res := <-p.result:
		return answered(id, res)
	case <-timer.C:
	case <-ctx.Done():
	}

	b.qmu.Lock()
	_, unanswered := b.pending[id]
	delete(b.pending, id)
	delivered := p.delivered
	p.dropped = !delivered
	b.qmu.Unlock()
	if delivered && !unanswered {
		return answered(id, <-p.result)
	}
	if delivered {
		return "", nil, errors.New("no answer from the Mac in time: it received the command, which may still be running or have run")
	}
	return "", nil, errors.New("no answer from the Mac in time: it never picked the command up, so it was dropped and nothing ran")
}

func answered(id string, res Result) (string, json.RawMessage, error) {
	if !res.OK {
		if res.Error == "" {
			res.Error = "the Mac reported a failure without an error text"
		}
		return "", nil, errors.New(res.Error)
	}
	return id, res.Result, nil
}

func newID() string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}
