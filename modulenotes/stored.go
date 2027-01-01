package modulenotes

import (
	"crypto/sha256"
	"encoding/hex"
)

// The operator stores release notes in ConfigMaps and the API reads them. Both
// use these names.
const (
	// AnnotationSource, AnnotationModule and AnnotationDigest say which bundle
	// the stored text belongs to.
	AnnotationSource = "gameplane.local/module-source"
	AnnotationModule = "gameplane.local/module-name"
	AnnotationDigest = "gameplane.local/module-digest"

	installedSuffix = "-changelog"
)

// OfferedName is the ConfigMap that holds the notes of the newest version of a
// module in one source. The names are hashed because together they can be longer
// than a ConfigMap name.
func OfferedName(source, module string) string {
	sum := sha256.Sum256([]byte(source + "/" + module))
	return "module-changelog-" + hex.EncodeToString(sum[:8])
}

// InstalledName is the ConfigMap that holds the notes of the bundle behind a
// GameTemplate.
func InstalledName(template string) string { return template + installedSuffix }
