//go:build !linux

package route

// NewStatic returns a module that can do nothing: routes are a Linux matter.
// It exists so that the agent builds on a developer's Mac.
func NewStatic() *Static { return &Static{} }
