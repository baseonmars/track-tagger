// Package service owns the review server, watcher, and their shared storage.
package service

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"track-tagger/internal/app"
	"track-tagger/internal/notesmodel"
	"track-tagger/internal/webui"
)

type Options struct {
	app.Options
	Addr                string
	Remote              bool
	Token               string
	Poll                bool
	Reconcile           time.Duration
	FallbackPort        bool
	NoteSuggestionsPath string
}

type Session struct {
	url                      string
	engine                   *app.Engine
	noteSuggestionsAvailable bool
	cancel                   context.CancelFunc
	done                     chan struct{}
	mu                       sync.Mutex
	err                      error
}

// Start validates configuration and binds before starting any watcher work.
func Start(ctx context.Context, opts Options, log func(string)) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.Settle < 0 || opts.Reconcile < 0 {
		return nil, errors.New("invalid time interval")
	}
	if opts.Addr == "" {
		opts.Addr = "127.0.0.1:8787"
	}
	e, err := app.New(opts.Options)
	if err != nil {
		return nil, err
	}
	cfg := webui.Config{Addr: opts.Addr, Remote: opts.Remote, Token: opts.Token, Writable: e.Mode != app.DryRun}
	backend := app.WebBackend{E: e}
	if opts.NoteSuggestionsPath != "" {
		model, loadErr := notesmodel.Load(opts.NoteSuggestionsPath)
		if loadErr != nil {
			if log != nil {
				log("Show-notes suggestions unavailable: " + loadErr.Error())
			}
		} else {
			backend.NoteModel = model
			cfg.NoteSuggestions = true
		}
	}
	h, err := webui.New(cfg, backend)
	if err != nil {
		return nil, err
	}
	listener, err := listen(opts)
	if err != nil {
		return nil, err
	}
	if err = e.OpenStorage(); err != nil {
		_ = listener.Close()
		_ = e.Close()
		return nil, err
	}
	session := startSession(ctx, opts, e, listener, h, log)
	session.noteSuggestionsAvailable = cfg.NoteSuggestions
	return session, nil
}

func startSession(ctx context.Context, opts Options, e *app.Engine, listener net.Listener, h http.Handler, log func(string)) *Session {
	ctx, cancel := context.WithCancel(ctx)
	s := &Session{url: "http://" + listener.Addr().String(), engine: e, cancel: cancel, done: make(chan struct{})}
	results := make(chan error, 2)
	go func() { results <- webui.ServeListener(ctx, listener, h) }()
	go func() { results <- e.Watch(ctx, opts.Poll, opts.Reconcile, log) }()
	go func() {
		first := <-results
		cancel()
		second := <-results
		// Both request handlers and watcher transactions have finished now.
		closeErr := e.Close()
		s.mu.Lock()
		s.err = errors.Join(normalError(first), normalError(second), closeErr)
		s.mu.Unlock()
		close(s.done)
	}()
	return s
}

func listen(opts Options) (net.Listener, error) {
	listener, err := net.Listen("tcp", opts.Addr)
	if err == nil || !opts.FallbackPort || !addressInUse(err) {
		return listener, err
	}
	host, _, splitErr := net.SplitHostPort(opts.Addr)
	ip := net.ParseIP(host)
	if splitErr != nil || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
		return nil, fmt.Errorf("fallback requires a loopback address: %w", err)
	}
	return net.Listen("tcp", net.JoinHostPort(host, "0"))
}

func normalError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return err
}

func (s *Session) URL() string { return s.url }

// NoteSuggestionsAvailable reports whether the requested model pack was loaded.
func (s *Session) NoteSuggestionsAvailable() bool { return s.noteSuggestionsAvailable }

type Status = app.ProcessingStatus
type Attention = app.ProcessingAttention

// Status is safe to poll while the session runs or stops. It reads a published
// snapshot without waiting for the watcher, storage or an active scan.
func (s *Session) Status() Status {
	if s == nil || s.engine == nil {
		return Status{Stopped: true}
	}
	select {
	case <-s.done:
		return Status{Stopped: true}
	default:
		return s.engine.ProcessingStatus()
	}
}

// Stop waits without a forced timeout so active media work retains its storage.
// It is safe to call concurrently or more than once.
func (s *Session) Stop() { s.cancel(); <-s.done }

func (s *Session) Done() <-chan struct{} { return s.done }

// Err returns the final lifecycle error after Done is closed.
func (s *Session) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}
