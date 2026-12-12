package auth

// ClusterInventory describes the allowed sections of the selected cluster.
// Full preserves the historical unredacted cluster:read projection.
type ClusterInventory struct {
	Full, Health, Nodes, Storage, Usage bool
}

// InventoryOn accepts only whole-cluster grants for the selected registration.
func (u *User) InventoryOn(cluster string) ClusterInventory {
	has := func(key string) bool { return u.Can(key, true, cluster, "") }
	if has("cluster:read") {
		return ClusterInventory{Full: true, Health: true, Nodes: true, Storage: true, Usage: true}
	}
	return ClusterInventory{Health: has("cluster:health:read"), Nodes: has("cluster:nodes:read"),
		Storage: has("cluster:storage:read"), Usage: has("cluster:usage:read")}
}

// Allows checks whether this route has any fields the actor may read.
func (i ClusterInventory) Allows(path string) bool {
	switch path {
	case "/cluster/info":
		return i.Health
	case "/cluster":
		return i.Nodes || i.Health
	case "/cluster/stats":
		return i.Nodes || i.Storage || i.Usage
	case "/fleet/inventory":
		return i.Health || i.Nodes || i.Storage || i.Usage
	default:
		return false
	}
}
