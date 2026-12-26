// Package pki holds the certificates of the connections between Gameplane
// parts (spec 057): the identity written in each certificate, how one is
// issued, how a part loads its own again for every connection, and the check
// of who is calling.
//
// This package uses the standard library only, so every part can import it.
// The issuing loop is in pki/issuer and its Kubernetes storage in
// pki/kubestore.
package pki
