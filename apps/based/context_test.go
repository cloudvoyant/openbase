package main

import (
	"context"
	"sync"

	"github.com/cloudvoyant/openbase/libs/goutils/osx"
	"github.com/cloudvoyant/openbase/libs/openbase"
)

// Fixtures -------------------------------------------------------------------

type fakeRunner struct {
	mu      sync.Mutex
	calls   []osx.ExecSpec
	handler func(ctx context.Context, spec osx.ExecSpec) (string, error)
	stream  func(ctx context.Context, spec osx.ExecSpec) error
}

func (f *fakeRunner) Run(ctx context.Context, spec osx.ExecSpec) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	f.mu.Unlock()
	if f.handler != nil {
		return f.handler(ctx, spec)
	}
	return "", nil
}

func (f *fakeRunner) RunStreaming(ctx context.Context, spec osx.ExecSpec) error {
	f.mu.Lock()
	f.calls = append(f.calls, spec)
	f.mu.Unlock()
	if f.stream != nil {
		return f.stream(ctx, spec)
	}
	return nil
}

func envMap(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

func testBasedContext(runner osx.CommandRunner, org string) *BasedContext {
	return &BasedContext{
		Client: &openbase.Client{
			Org:       org,
			Runner:    runner,
			EnvLookup: envMap(nil),
		},
		HTTPClient: defaultHTTPClient,
	}
}
