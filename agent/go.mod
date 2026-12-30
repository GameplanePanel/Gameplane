module github.com/GameplanePanel/gameplane/agent

go 1.27.0

// netguard is an in-repo module (no published version); resolve it locally
// both inside the workspace (go.work) and in standalone module/Docker builds.
replace github.com/GameplanePanel/gameplane/netguard => ../netguard

// gameaction is an in-repo module (no published version); resolve it locally
// both inside the workspace (go.work) and in standalone module/Docker builds.
replace github.com/GameplanePanel/gameplane/gameaction => ../gameaction

replace github.com/GameplanePanel/gameplane/gp-module => ../gp-module

replace github.com/GameplanePanel/gameplane/gameversion => ../gameversion

replace github.com/GameplanePanel/gameplane/i18n => ../i18n

replace github.com/GameplanePanel/gameplane/themepkg => ../themepkg

require (
	github.com/GameplanePanel/gameplane/gameaction v0.0.0
	github.com/GameplanePanel/gameplane/gp-module v0.0.0
	github.com/GameplanePanel/gameplane/netguard v0.0.0
	github.com/coder/websocket v1.8.17
	github.com/go-chi/chi/v5 v5.5.0
	github.com/prometheus/client_golang v1.25.0
	golang.org/x/crypto v0.62.0
	golang.org/x/sys v0.51.0
	k8s.io/apimachinery v0.38.0
	k8s.io/client-go v0.38.0
	sigs.k8s.io/json v0.0.0-20250730193827-2d320260d730
)

require (
	github.com/beorn7/perks v1.0.1 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/davecgh/go-spew v1.1.2-0.20180830191138-d8f796af33cc // indirect
	github.com/fxamacker/cbor/v2 v2.9.4 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-openapi/jsonpointer v1.0.2 // indirect
	github.com/go-openapi/jsonreference v1.0.2 // indirect
	github.com/google/gnostic-models v0.7.1 // indirect
	github.com/klauspost/compress v1.20.2 // indirect
	github.com/munnerz/goautoneg v0.0.0-20191010083416-a7dc8b61c822 // indirect
	github.com/prometheus/client_model v0.6.3 // indirect
	github.com/prometheus/common v0.72.0 // indirect
	github.com/prometheus/procfs v0.22.0 // indirect
	github.com/x448/float16 v0.8.4 // indirect
	go.yaml.in/yaml/v2 v2.4.4 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/oauth2 v0.37.0 // indirect
	golang.org/x/term v0.49.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/time v0.16.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	gopkg.in/evanphx/json-patch.v4 v4.13.0 // indirect
	gopkg.in/inf.v0 v0.9.1 // indirect
	k8s.io/klog/v2 v2.140.0 // indirect
	k8s.io/kube-openapi v0.0.0-20261014044854-ca3452a79603 // indirect
	k8s.io/utils v0.0.0-20260707023825-cf1189d6abe3 // indirect
	sigs.k8s.io/randfill v1.0.0 // indirect
	sigs.k8s.io/structured-merge-diff/v7 v7.0.1 // indirect
	sigs.k8s.io/yaml v1.6.0 // indirect
)
