//go:build nojs

package codemode

import (
	"context"
	"errors"
)

// ErrJSDisabled is returned by Execute when the build excludes JavaScript
// support via the nojs build tag.
var ErrJSDisabled = errors.New("js support disabled at build time")

// Runtime is a stub used when JavaScript support is disabled at build time
// via the nojs build tag. It accepts the same configuration as the real
// runtime but reports an error on every Execute call.
type Runtime struct {
	catalog Catalog
	opts    Options
}

// New constructs a stub Runtime for catalog.
func New(catalog Catalog, opts Options) *Runtime {
	return &Runtime{catalog: catalog, opts: opts}
}

// Execute always fails because JavaScript support is disabled at build time.
func (*Runtime) Execute(_ context.Context, _ string) (Execution, error) {
	return Execution{}, ErrJSDisabled
}
