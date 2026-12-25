// Package storage persists services and sealed credentials.
package storage

import (
	"context"

	"github.com/R-zin/Loom/internal/domain"
)

// Repository is the persistence contract. Implementations return
// domain.ErrNotFound and domain.ErrConflict, and never share memory with callers.
//
// Updates are optimistic: the Revision passed in must be the stored one, or the
// update fails with ErrConflict. The stored revision becomes Revision+1.
type Repository interface {
	CreateService(ctx context.Context, s domain.Service) error
	GetService(ctx context.Context, tenant, name string) (domain.Service, error)
	ListServices(ctx context.Context, tenant string) ([]domain.Service, error)
	UpdateService(ctx context.Context, s domain.Service) error
	// DeleteService also deletes the service's keys.
	DeleteService(ctx context.Context, id string) error

	CreateKey(ctx context.Context, k domain.KeyCredential) error
	GetKey(ctx context.Context, serviceID, id string) (domain.KeyCredential, error)
	ListKeys(ctx context.Context, serviceID string) ([]domain.KeyCredential, error)
	// ListAllKeys spans every service; it exists for KEK rotation.
	ListAllKeys(ctx context.Context) ([]domain.KeyCredential, error)
	UpdateKey(ctx context.Context, k domain.KeyCredential) error
	DeleteKey(ctx context.Context, serviceID, id string) error

	Ping(ctx context.Context) error
	Close() error
}
