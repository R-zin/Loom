package proxy

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/R-zin/Loom/internal/compiler"
	"github.com/R-zin/Loom/internal/domain"
)

// Tool is an operation that is published to agents.
type Tool struct {
	Name string // see domain.ToolName
	*compiler.Tool
}

// Toolset is a service and its published operations.
type Toolset struct {
	Service domain.Service
	Tools   []Tool
}

// Service returns an active service.
func (e *Engine) Service(ctx context.Context, tenant, name string) (domain.Service, error) {
	v, err := e.resolve(ctx, tenant, name)
	if err != nil {
		return domain.Service{}, err
	}
	return v.Service, nil
}

// Toolsets lists the tools of a tenant's active services, sorted by name.
// include selects the services. One that cannot be loaded is left out, so that
// it does not cost agents all the others.
func (e *Engine) Toolsets(ctx context.Context, tenant string, include func(service string) bool) ([]Toolset, error) {
	services, err := e.catalog.services(ctx, tenant)
	if err != nil {
		return nil, err
	}
	var (
		out    []Toolset
		failed error
	)
	for _, s := range services {
		if s.Status != domain.StatusActive || !include(s.Name) {
			continue
		}
		v, err := e.resolve(ctx, tenant, s.Name)
		if err != nil {
			e.log.WarnContext(ctx, "tools left out", "service", s.Name, "error", err)
			failed = err
			continue
		}
		if tools := e.tools(ctx, v); len(tools) > 0 {
			out = append(out, Toolset{v.Service, tools})
		}
	}
	if len(out) == 0 {
		return nil, failed
	}
	return out, nil
}

func (e *Engine) tools(ctx context.Context, v *view) []Tool {
	var out []Tool
	for _, operation := range slices.Sorted(maps.Keys(v.Operations)) {
		spec := v.Operations[operation]
		if spec.Tool == nil {
			continue
		}
		name, ok := domain.ToolName(v.Service.Name, operation)
		op, err := e.compiler.Compile(spec)
		if err != nil || !ok { // registered under other rules than today's
			e.log.WarnContext(ctx, "tool left out", "service", v.label, "operation", operation, "error", err)
			continue
		}
		out = append(out, Tool{name, op.Tool()})
	}
	return out
}

// Tool returns one published operation. Route runs it.
func (e *Engine) Tool(ctx context.Context, tenant, service, operation string, l *Labels) (*compiler.Tool, error) {
	v, err := e.resolve(ctx, tenant, service)
	if err != nil {
		return nil, err
	}
	l.Service = v.label
	spec, ok := v.Operations[operation]
	if !ok || spec.Tool == nil {
		return nil, fmt.Errorf("tool: %w", domain.ErrNotFound)
	}
	l.Operation = operation
	op, err := e.compiler.Compile(spec)
	if err != nil {
		return nil, err
	}
	return op.Tool(), nil
}
