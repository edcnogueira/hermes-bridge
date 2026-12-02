package bridge

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/jamillosantos/logctx"
	"go.uber.org/zap"
)

const (
	notifyTimeout   = 2 * time.Minute
	maxResultLength = 3000
)

func (b *Bridge) notify(ctx context.Context, job Job) {
	if b.opts.NotifyTarget == "" {
		return
	}
	head := "✅ Tarefa concluída · " + job.Project
	if job.State == StateFailed {
		head = fmt.Sprintf("❌ Tarefa falhou (status %d) · %s", *job.ExitStatus, job.Project)
	}
	body := job.Result
	if r := []rune(body); len(r) > maxResultLength {
		body = string(r[:maxResultLength])
	}
	if strings.TrimSpace(body) == "" {
		body = "(sem resumo)"
	}
	messages := []string{head + "\njob " + job.ID + "\n\n" + body}
	for _, path := range job.Files {
		messages = append(messages, "[[as_document]] MEDIA:"+path)
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notifyTimeout)
	defer cancel()
	sent := 0
	for _, message := range messages {
		if err := b.opts.Run(ctx, b.opts.HermesBin, "send", "--to", b.opts.NotifyTarget, message); err != nil {
			logctx.Error(ctx, "failed to send job notification", zap.String("job", job.ID), zap.Error(err))
			continue
		}
		sent++
	}
	logctx.Info(ctx, "job notified", zap.String("job", job.ID), zap.String("state", job.State), zap.Int("sent", sent), zap.Int("messages", len(messages)))
}

func execRun(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput() //nolint:gosec
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, args[0], err, bytes.TrimSpace(out))
	}
	return nil
}
