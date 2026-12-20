package db

import "context"

// LockModuleWrites orders panel installations and source changes with bundle
// publication. A ConfigMap resourceVersion cannot guard a concurrent Module
// creation. Keep uploads and validation outside this short read/write section.
//
// SQLite runs one API process. On PostgreSQL, the local mutex also limits
// each process to one lock transaction so fresh authorization reads can use
// the rest of its connection pool, even with many concurrent publishers.
func (s *Store) LockModuleWrites(ctx context.Context) (func(), error) {
	s.moduleWrites.Lock()
	if err := ctx.Err(); err != nil {
		s.moduleWrites.Unlock()
		return nil, err
	}
	if s.Driver != "postgres" {
		return s.moduleWrites.Unlock, nil
	}
	tx, err := s.beginSerialized(ctx, "gameplane.module-writes")
	if err != nil {
		s.moduleWrites.Unlock()
		return nil, err
	}
	return func() {
		_ = tx.Rollback()
		s.moduleWrites.Unlock()
	}, nil
}
