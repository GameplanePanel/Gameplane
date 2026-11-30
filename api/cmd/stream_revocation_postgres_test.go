//go:build postgres

package main

import "testing"

// The stream runs on one replica and its authorization is removed through the
// other, as when a logout reaches a different API pod.
func TestStreamRevocationPostgres(t *testing.T) {
	stores := runtimeReplicas(t)
	runStreamRevocation(t, stores[0], stores[1])
}

func TestStreamRevocationUnderLoadPostgres(t *testing.T) {
	stores := runtimeReplicas(t)
	runStreamRevocationUnderLoad(t, stores[0], stores[1])
}
