package storage

import (
	"cmp"
	"context"
	"slices"
	"sync"

	"github.com/R-zin/Loom/internal/domain"
)

// Memory is a Repository for tests and throwaway deployments.
type Memory struct {
	mu       sync.RWMutex
	services map[string]domain.Service
	keys     map[string]domain.KeyCredential
	ops      map[opKey]domain.Operation
	callers  map[string]domain.Caller
}

type opKey struct{ serviceID, name string }

// NewMemory returns an empty in-memory repository.
func NewMemory() *Memory {
	return &Memory{
		services: map[string]domain.Service{},
		keys:     map[string]domain.KeyCredential{},
		ops:      map[opKey]domain.Operation{},
		callers:  map[string]domain.Caller{},
	}
}

func (m *Memory) findService(tenant, name string) (domain.Service, bool) {
	for _, s := range m.services {
		if s.Tenant == tenant && s.Name == name {
			return s, true
		}
	}
	return domain.Service{}, false
}

// CreateService implements Repository.
func (m *Memory) CreateService(_ context.Context, s domain.Service) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, idTaken := m.services[s.ID]
	if _, nameTaken := m.findService(s.Tenant, s.Name); idTaken || nameTaken {
		return domain.ErrConflict
	}
	m.services[s.ID] = s.Clone()
	return nil
}

// GetService implements Repository.
func (m *Memory) GetService(_ context.Context, tenant, name string) (domain.Service, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.findService(tenant, name)
	if !ok {
		return domain.Service{}, domain.ErrNotFound
	}
	return s.Clone(), nil
}

// ListServices implements Repository.
func (m *Memory) ListServices(_ context.Context, tenant string) ([]domain.Service, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.Service{}
	for _, s := range m.services {
		if s.Tenant == tenant {
			out = append(out, s.Clone())
		}
	}
	slices.SortFunc(out, func(a, b domain.Service) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// UpdateService implements Repository.
func (m *Memory) UpdateService(_ context.Context, s domain.Service) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.services[s.ID]
	if !ok {
		return domain.ErrNotFound
	}
	if cur.Revision != s.Revision {
		return domain.ErrConflict
	}
	s = s.Clone()
	s.Tenant, s.Name, s.CreatedAt = cur.Tenant, cur.Name, cur.CreatedAt
	s.Revision++
	m.services[s.ID] = s
	return nil
}

// DeleteService implements Repository.
func (m *Memory) DeleteService(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.services[id]; !ok {
		return domain.ErrNotFound
	}
	delete(m.services, id)
	for kid, k := range m.keys {
		if k.ServiceID == id {
			delete(m.keys, kid)
		}
	}
	for ok := range m.ops {
		if ok.serviceID == id {
			delete(m.ops, ok)
		}
	}
	return nil
}

// CreateKey implements Repository.
func (m *Memory) CreateKey(_ context.Context, k domain.KeyCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.services[k.ServiceID]; !ok {
		return domain.ErrNotFound
	}
	if _, taken := m.keys[k.ID]; taken {
		return domain.ErrConflict
	}
	for _, other := range m.keys {
		if other.ServiceID == k.ServiceID && other.Label == k.Label {
			return domain.ErrConflict
		}
	}
	m.keys[k.ID] = k.Clone()
	return nil
}

// GetKey implements Repository.
func (m *Memory) GetKey(_ context.Context, serviceID, id string) (domain.KeyCredential, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	k, ok := m.keys[id]
	if !ok || k.ServiceID != serviceID {
		return domain.KeyCredential{}, domain.ErrNotFound
	}
	return k.Clone(), nil
}

func (m *Memory) listKeys(match func(domain.KeyCredential) bool) []domain.KeyCredential {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.KeyCredential{}
	for _, k := range m.keys {
		if match(k) {
			out = append(out, k.Clone())
		}
	}
	slices.SortFunc(out, func(a, b domain.KeyCredential) int {
		return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	return out
}

// ListKeys implements Repository.
func (m *Memory) ListKeys(_ context.Context, serviceID string) ([]domain.KeyCredential, error) {
	return m.listKeys(func(k domain.KeyCredential) bool { return k.ServiceID == serviceID }), nil
}

// ListAllKeys implements Repository.
func (m *Memory) ListAllKeys(context.Context) ([]domain.KeyCredential, error) {
	return m.listKeys(func(domain.KeyCredential) bool { return true }), nil
}

// UpdateKey implements Repository.
func (m *Memory) UpdateKey(_ context.Context, k domain.KeyCredential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.keys[k.ID]
	if !ok || cur.ServiceID != k.ServiceID {
		return domain.ErrNotFound
	}
	if cur.Revision != k.Revision {
		return domain.ErrConflict
	}
	for _, other := range m.keys {
		if other.ID != k.ID && other.ServiceID == k.ServiceID && other.Label == k.Label {
			return domain.ErrConflict
		}
	}
	k = k.Clone()
	k.CreatedAt = cur.CreatedAt
	k.Revision++
	m.keys[k.ID] = k
	return nil
}

// DeleteKey implements Repository.
func (m *Memory) DeleteKey(_ context.Context, serviceID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if k, ok := m.keys[id]; !ok || k.ServiceID != serviceID {
		return domain.ErrNotFound
	}
	delete(m.keys, id)
	return nil
}

// PutOperation implements Repository.
func (m *Memory) PutOperation(_ context.Context, op domain.Operation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.services[op.ServiceID]; !ok {
		return domain.ErrNotFound
	}
	op.Spec = op.Spec.Clone()
	m.ops[opKey{op.ServiceID, op.Name}] = op
	return nil
}

// GetOperation implements Repository.
func (m *Memory) GetOperation(_ context.Context, serviceID, name string) (domain.Operation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	op, ok := m.ops[opKey{serviceID, name}]
	if !ok {
		return domain.Operation{}, domain.ErrNotFound
	}
	op.Spec = op.Spec.Clone()
	return op, nil
}

// ListOperations implements Repository.
func (m *Memory) ListOperations(_ context.Context, serviceID string) ([]domain.Operation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.Operation{}
	for k, op := range m.ops {
		if k.serviceID == serviceID {
			op.Spec = op.Spec.Clone()
			out = append(out, op)
		}
	}
	slices.SortFunc(out, func(a, b domain.Operation) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// DeleteOperation implements Repository.
func (m *Memory) DeleteOperation(_ context.Context, serviceID, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.ops[opKey{serviceID, name}]; !ok {
		return domain.ErrNotFound
	}
	delete(m.ops, opKey{serviceID, name})
	return nil
}

// CreateCaller implements Repository.
func (m *Memory) CreateCaller(_ context.Context, c domain.Caller) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, other := range m.callers {
		if other.ID == c.ID || (other.Tenant == c.Tenant && other.Name == c.Name) {
			return domain.ErrConflict
		}
	}
	m.callers[c.ID] = c.Clone()
	return nil
}

// GetCaller implements Repository.
func (m *Memory) GetCaller(_ context.Context, id string) (domain.Caller, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.callers[id]
	if !ok {
		return domain.Caller{}, domain.ErrNotFound
	}
	return c.Clone(), nil
}

// ListCallers implements Repository.
func (m *Memory) ListCallers(_ context.Context, tenant string) ([]domain.Caller, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []domain.Caller{}
	for _, c := range m.callers {
		if c.Tenant == tenant {
			out = append(out, c.Clone())
		}
	}
	slices.SortFunc(out, func(a, b domain.Caller) int { return cmp.Compare(a.Name, b.Name) })
	return out, nil
}

// UpdateCaller implements Repository.
func (m *Memory) UpdateCaller(_ context.Context, c domain.Caller) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.callers[c.ID]
	if !ok {
		return domain.ErrNotFound
	}
	if cur.Revision != c.Revision {
		return domain.ErrConflict
	}
	c = c.Clone()
	c.Tenant, c.Name, c.CreatedAt = cur.Tenant, cur.Name, cur.CreatedAt
	c.Revision++
	m.callers[c.ID] = c
	return nil
}

// DeleteCaller implements Repository.
func (m *Memory) DeleteCaller(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.callers[id]; !ok {
		return domain.ErrNotFound
	}
	delete(m.callers, id)
	return nil
}

// Ping implements Repository.
func (m *Memory) Ping(context.Context) error { return nil }

// Close implements Repository.
func (m *Memory) Close() error { return nil }
