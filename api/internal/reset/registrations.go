package reset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// The standalone watcher writes status and advances the resource version on
// every probe. Only remove those two fields, keeping the binding to the full
// registration UID, kubeconfig reference, gateway destination and TLS Secret.
func encodeRegistrations(ctx context.Context, q db.Reader, enc *json.Encoder) error {
	rows, err := q.QueryContext(ctx, `SELECT namespace,name,uid,version,payload FROM management_objects
		WHERE kind='clusters' ORDER BY namespace,name`)
	if err != nil {
		return fmt.Errorf("read registrations: %w", err)
	}
	defer func() { _ = rows.Close() }()
	// Mark this coverage even on an empty installation. An earlier beta
	// checkpoint that ignored these tables must never verify a deletion.
	if err := enc.Encode("management_objects.clusters"); err != nil {
		return fmt.Errorf("encode registration marker: %w", err)
	}
	for rows.Next() {
		var ns, name, uid, payload string
		var version int64
		if err := rows.Scan(&ns, &name, &uid, &version, &payload); err != nil {
			return fmt.Errorf("scan registration: %w", err)
		}
		var obj unstructured.Unstructured
		if ns != "" || name == "" || uid == "" || version < 1 || json.Unmarshal([]byte(payload), &obj.Object) != nil ||
			obj.GetName() != name || obj.GetNamespace() != ns || string(obj.GetUID()) != uid ||
			obj.GetResourceVersion() != strconv.FormatInt(version, 10) {
			return errors.New("invalid standalone registration or mismatched identity")
		}
		delete(obj.Object, "status")
		obj.SetResourceVersion("")
		if err := enc.Encode(obj.Object); err != nil {
			return fmt.Errorf("encode registration: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate registrations: %w", err)
	}
	return nil
}
