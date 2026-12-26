package kube

// WorkloadClientPin records the local workload and management bindings across
// a collection read. A pin never replaces a live registration/namespace check.
type WorkloadClientPin struct {
	registry *Registry
	cluster  string
	start    workloadClient
}

// PinWorkloadClient captures both clients, the registered UID and the tracked
// credential reference under a single registry read lock.
func (r *Registry) PinWorkloadClient(cluster string) WorkloadClientPin {
	return WorkloadClientPin{registry: r, cluster: cluster, start: r.workloadClient(cluster)}
}

// Client returns the original workload client for reads within this pin.
func (p WorkloadClientPin) Client() *Client { return p.start.client }

// Current checks for a replacement without I/O, including inside a database
// snapshot after all external identity lookups have finished.
func (p WorkloadClientPin) Current(r *Registry, cluster string) bool {
	return r != nil && r == p.registry && cluster == p.cluster && p.start.client != nil &&
		p.start.management != nil && p.start == r.workloadClient(cluster)
}
