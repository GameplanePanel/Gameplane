package rbac

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// FileAccess is the single authorization surface for GameServer file operations (spec 040).
// The dashboard file routes, the SFTP endpoint's session routes and the SFTP server listing all
// go through it, so the rules for "may this user do X to these files" live in one place.
//
// UID-bound requests use the same concrete selector policy as the agent.

// FileAction names one file operation.
type FileAction string

// File actions. Each maps to read-class or write-class authorization, see filePermission.
const (
	FileList     FileAction = "list"
	FileStat     FileAction = "stat"
	FileRead     FileAction = "read"
	FileDownload FileAction = "download"
	FileCreate   FileAction = "create"
	FileWrite    FileAction = "write"
	FileUpload   FileAction = "upload"
	FileRename   FileAction = "rename"
	FileMkdir    FileAction = "mkdir"
	FileDelete   FileAction = "delete"
)

// FileTarget identifies the server and the paths an action touches. Paths is empty for
// route-level checks; FileRename requires two paths (from, to) when the handler checks its body.
type FileTarget struct {
	Cluster   string
	Namespace string
	Server    string
	Paths     []string
}

// ServerRef names one GameServer.
type ServerRef struct {
	UID       string
	Cluster   string
	Namespace string
	Name      string
	CanUpload bool
	proof     *fileDiscoveryProof
}

// FileAccess decides which servers a user may see and which file operations they may perform.
type FileAccess interface {
	// VisibleServers lists servers with a usable file listing on this cluster.
	VisibleServers(ctx context.Context, user *auth.User, cluster string) ([]ServerRef, error)
	// Allow returns ErrFileAccessDenied unless user may perform action on target.
	Allow(ctx context.Context, user *auth.User, action FileAction, target FileTarget) error
	// FilterEntries returns the directory entries of target the user may see.
	FilterEntries(ctx context.Context, user *auth.User, target FileTarget, names []string) ([]string, error)
}

// ErrFileAccessDenied is returned when a file operation is not permitted.
var ErrFileAccessDenied = errors.New("file access denied")

// ServerLister lists GameServers of one namespace on one cluster. *kube.Registry implements it.
type ServerLister interface {
	ListServers(ctx context.Context, cluster, ns string) ([]unstructured.Unstructured, error)
}

// Legacy permission keys used by callers without a runtime.
const (
	filePermRead  = "servers:read"
	filePermWrite = "servers:write"
)

// FileChecker enforces the bound per-server file policy. Callers without a
// runtime can use a namespaced file permission or ownership of the live server.
type FileChecker struct {
	fetch   ServerFetcher
	list    ServerLister
	Runtime *access.Runtime
}

// NewFileAccess returns the FileAccess used by the API. fetch resolves ownership
// and list enumerates servers for VisibleServers. Either may be nil, which
// disables the feature that needs it.
func NewFileAccess(fetch ServerFetcher, list ServerLister) *FileChecker {
	return &FileChecker{fetch: fetch, list: list}
}

// filePermission maps an action to the permission it needs. Read-class actions need servers:read,
// everything that changes files needs servers:write (the same split the rule table made for GET
// and non-GET requests under /servers).
func filePermission(action FileAction) (string, bool) {
	switch action {
	case FileList, FileStat, FileRead, FileDownload:
		return filePermRead, true
	case FileCreate, FileWrite, FileUpload, FileRename, FileMkdir, FileDelete:
		return filePermWrite, true
	}
	return "", false
}

// Allow returns ErrFileAccessDenied unless user may perform action on target.
func (c *FileChecker) Allow(ctx context.Context, user *auth.User, action FileAction, target FileTarget) error {
	_, err := c.AllowBound(ctx, user, action, target)
	return err
}

// AllowBound returns the context used by the proxy and stream revalidation.
// For an owner grant, it binds the context to the exact live server.
func (c *FileChecker) AllowBound(ctx context.Context, user *auth.User, action FileAction, target FileTarget) (context.Context, error) {
	if policy, ok := BoundFilePolicy(ctx); ok {
		binding, found := access.ServerFrom(ctx)
		if !found || user == nil || binding.Snapshot.UserID != user.ID ||
			ValidateServerIdentity(ctx, target.Cluster, target.Namespace, target.Server, policy.UID) != nil ||
			!filePathsAllowed(policy, action, target.Paths) {
			return ctx, ErrFileAccessDenied
		}
		return ctx, nil
	}
	if c.Runtime != nil || access.RuntimeFrom(ctx) != nil {
		return ctx, ErrFileAccessDenied
	}
	if user == nil {
		return ctx, ErrFileAccessDenied
	}
	if action == FileRename {
		// The route-level check (no paths yet) gates on write-class access; the rename handler
		// passes [from, to] and checks delete on from and write on to.
		if len(target.Paths) == 0 {
			return c.allowOne(ctx, user, filePermWrite, target)
		}
		if len(target.Paths) != 2 {
			return ctx, ErrFileAccessDenied
		}
		// The compatibility adapter uses the historical write grant for both paths.
		bound, err := c.allowOne(ctx, user, filePermWrite, target)
		if err != nil {
			return ctx, err
		}
		return c.allowOne(bound, user, filePermWrite, target)
	}
	perm, ok := filePermission(action)
	if !ok {
		return ctx, ErrFileAccessDenied
	}
	return c.allowOne(ctx, user, perm, target)
}

// allowOne checks the namespaced permission and then ownership of the target.
func (c *FileChecker) allowOne(ctx context.Context, user *auth.User, perm string, target FileTarget) (context.Context, error) {
	if user.Can(perm, true, target.Cluster, target.Namespace) {
		return ctx, nil
	}
	if c.fetch != nil {
		if bound, ok := bindServerGrant(ctx, c.fetch, target.Cluster, target.Namespace, target.Server, user.ID); ok {
			return bound, nil
		}
	}
	return ctx, ErrFileAccessDenied
}

// FilterEntries applies the caller's listing selectors to a single directory.
func (c *FileChecker) FilterEntries(ctx context.Context, user *auth.User, target FileTarget, names []string) ([]string, error) {
	if len(target.Paths) > 1 {
		return nil, ErrFileAccessDenied
	}
	if err := c.Allow(ctx, user, FileList, target); err != nil {
		return nil, err
	}
	if policy, ok := BoundFilePolicy(ctx); ok {
		return visibleFileNames(policy, target.Paths, names), nil
	}
	return names, nil
}

// VisibleServers lists the servers on cluster the user may see, sorted by namespace then name.
func (c *FileChecker) VisibleServers(ctx context.Context, user *auth.User, cluster string) ([]ServerRef, error) {
	if user == nil {
		return nil, ErrFileAccessDenied
	}
	if c.fetch == nil || !containsID(c.fetch.IDs(), cluster) {
		return nil, scope.ErrForbiddenCluster
	}
	if c.list == nil {
		return nil, errors.New("file access: server lister not configured")
	}
	var out []ServerRef
	var err error
	if c.Runtime != nil {
		out, err = c.visibleFileServers(ctx, user, cluster)
	} else {
		out, err = c.legacyFileServers(ctx, user, cluster)
	}
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (c *FileChecker) legacyFileServers(ctx context.Context, user *auth.User, cluster string) ([]ServerRef, error) {
	var out []ServerRef
	for _, ns := range scope.AllowedNamespaces {
		items, err := c.list.ListServers(ctx, cluster, ns)
		if err != nil {
			return nil, fmt.Errorf("list servers in %s: %w", ns, err)
		}
		readAll := user.Can(filePermRead, true, cluster, ns)
		for i := range items {
			obj := &items[i]
			if obj.GetDeletionTimestamp() != nil {
				continue
			}
			if !readAll && ownershipRole(obj, user.ID) == roleNone {
				continue
			}
			out = append(out, ServerRef{Cluster: cluster, Namespace: ns, Name: obj.GetName()})
		}
	}
	return out, nil
}

func containsID(ids []string, id string) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

// fileRouteRe matches /servers/{name}/files/{action}. The name cannot contain "/" or ":".
var fileRouteRe = regexp.MustCompile(`^/servers/([^/:]+)/files/([a-z]+)$`)

// fileRouteActions maps method and action segment to the FileAction the route performs.
//
// The compatibility adapter keeps the original read/write classes. Bound
// requests additionally check source and destination effects in bindFileRequest.
var fileRouteActions = map[string]map[string]FileAction{
	http.MethodGet: {
		"list": FileList, "review": FileList, "stat": FileStat, "read": FileRead,
		"download": FileDownload, "archive": FileDownload,
		// statfs reports the volume's free space, read-class like stat.
		"statfs": FileStat,
		// readlink reads a link's target, metadata like stat.
		"readlink": FileStat,
		// Edit sessions belong to a write in progress: reading one back or
		// asking its size is part of that write.
		"editread": FileWrite, "editstat": FileWrite,
	},
	http.MethodPost: {
		"archive": FileWrite, "write": FileWrite, "create": FileCreate,
		"upload": FileUpload, "mkdir": FileMkdir, "rename": FileRename,
		// chown changes metadata of one path in place, a write like any other.
		"chown": FileWrite,
		// setattr changes mode, times or size of one path in place.
		"setattr": FileWrite,
		// symlink and link create a new entry, like create.
		"symlink": FileCreate, "link": FileCreate,
		// Edit sessions (writes anywhere in a file, committed atomically).
		"editopen": FileWrite, "edittruncate": FileWrite, "editsync": FileWrite,
		"editcommit": FileWrite,
	},
	http.MethodDelete: {"delete": FileDelete, "editabort": FileWrite},
	http.MethodPut:    {"stream": FileUpload, "editwrite": FileWrite},
}

// FileActionForRoute reports whether method and path are one of the server file routes, and if so
// which action and server name they target. ok is false for every other request, which keeps the
// rule table's decision.
func FileActionForRoute(method, path string) (action FileAction, server string, ok bool) {
	m := fileRouteRe.FindStringSubmatch(path)
	if m == nil {
		return "", "", false
	}
	act, found := fileRouteActions[method][m[2]]
	if !found {
		return "", "", false
	}
	return act, m[1], true
}
