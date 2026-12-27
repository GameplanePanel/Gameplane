package handlers

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Provider credentials for s3:, b2: and azure: destinations.
//
// restic reads them only from its environment, so the destination Secret
// stores them under restic's variable names and the operator passes each one
// it finds to the restic containers (resticCredentialKeys in
// operator/internal/controller/backup_repo_access.go holds the same list).

const maxDestinationCredentialBytes = 4 << 10

// destinationCredentialKeys maps a repository scheme to the credential keys
// it accepts.
var destinationCredentialKeys = map[string][]string{
	"s3":    {"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_DEFAULT_REGION"},
	"b2":    {"B2_ACCOUNT_ID", "B2_ACCOUNT_KEY"},
	"azure": {"AZURE_ACCOUNT_NAME", "AZURE_ACCOUNT_KEY"},
}

// destinationCredentialPairs are the keys that must be given together, per
// scheme. An s3: destination may leave both out when the cluster already
// gives pods access to the bucket (an AWS node role); b2: and azure: need
// theirs.
var destinationCredentialPairs = map[string]struct {
	keys     [2]string
	optional bool
}{
	"s3":    {keys: [2]string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"}, optional: true},
	"b2":    {keys: [2]string{"B2_ACCOUNT_ID", "B2_ACCOUNT_KEY"}},
	"azure": {keys: [2]string{"AZURE_ACCOUNT_NAME", "AZURE_ACCOUNT_KEY"}},
}

// managedDestinationKeys are the Secret keys besides repo and password that
// the API writes; saving a destination removes those the new kind does not
// use.
func managedDestinationKeys() []string {
	keys := []string{destinationSSHKeyKey, destinationKnownHostsKey}
	for _, ks := range destinationCredentialKeys {
		keys = append(keys, ks...)
	}
	sort.Strings(keys)
	return keys
}

func repoScheme(repo string) string {
	repo = strings.TrimSpace(repo)
	if i := strings.Index(repo, ":"); i > 0 {
		return repo[:i]
	}
	return ""
}

// validateDestinationCredentials checks in.Credentials against the URL's
// scheme and trims the values.
func validateDestinationCredentials(in *destinationCreate) error {
	scheme := repoScheme(in.URL)
	allowed := destinationCredentialKeys[scheme]
	clean := map[string]string{}
	for k, v := range in.Credentials {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if v == configRedactedMarker {
			return fmt.Errorf("supply a fresh provider credential")
		}
		if !slices.Contains(allowed, k) {
			if len(allowed) == 0 {
				return fmt.Errorf("credentials are not used by %s: repositories", scheme)
			}
			return fmt.Errorf("credential %q does not apply to %s: repositories", k, scheme)
		}
		if len(v) > maxDestinationCredentialBytes {
			return fmt.Errorf("credential %s is too large", k)
		}
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("credential %s must be one line", k)
		}
		clean[k] = v
	}
	if pair, ok := destinationCredentialPairs[scheme]; ok {
		a, b := clean[pair.keys[0]] != "", clean[pair.keys[1]] != ""
		switch {
		case a != b:
			return fmt.Errorf("%s and %s go together", pair.keys[0], pair.keys[1])
		case !a && !pair.optional:
			return fmt.Errorf("a %s: repository needs %s and %s", scheme, pair.keys[0], pair.keys[1])
		}
	}
	in.Credentials = clean
	return nil
}

// hasDestinationCredentials reports whether the Secret holds any provider
// credential.
func hasDestinationCredentials(s *corev1.Secret) bool {
	for _, ks := range destinationCredentialKeys {
		for _, k := range ks {
			if hasSecretKey(s, k) {
				return true
			}
		}
	}
	return false
}
