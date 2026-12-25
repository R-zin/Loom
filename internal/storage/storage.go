// Package storage persists services, sealed credentials, operations and callers.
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
	// DeleteService also deletes the service's keys and operations.
	DeleteService(ctx context.Context, id string) error

	CreateKey(ctx context.Context, k domain.KeyCredential) error
	GetKey(ctx context.Context, serviceID, id string) (domain.KeyCredential, error)
	ListKeys(ctx context.Context, serviceID string) ([]domain.KeyCredential, error)
	// ListAllKeys spans every service; it exists for KEK rotation.
	ListAllKeys(ctx context.Context) ([]domain.KeyCredential, error)
	UpdateKey(ctx context.Context, k domain.KeyCredential) error
	DeleteKey(ctx context.Context, serviceID, id string) error

	// PutOperation creates or replaces the operation with the same name.
	PutOperation(ctx context.Context, op domain.Operation) error
	GetOperation(ctx context.Context, serviceID, name string) (domain.Operation, error)
	ListOperations(ctx context.Context, serviceID string) ([]domain.Operation, error)
	DeleteOperation(ctx context.Context, serviceID, name string) error

	CreateCaller(ctx context.Context, c domain.Caller) error
	GetCaller(ctx context.Context, id string) (domain.Caller, error)
	ListCallers(ctx context.Context, tenant string) ([]domain.Caller, error)
	UpdateCaller(ctx context.Context, c domain.Caller) error
	DeleteCaller(ctx context.Context, id string) error

	Ping(ctx context.Context) error
	Close() error
}
