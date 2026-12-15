package handlers

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestRedactRepoURL(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"s3:s3.amazonaws.com/bucket", "s3:s3.amazonaws.com/bucket"},
		{"rest:https://host:8000/repo", "rest:https://host:8000/repo"},
		{"rest:https://alice:s3cret@host:8000/repo", "rest:https://alice:***@host:8000/repo"},
		{"rest:https://alice:pa/ss@host/repo", "rest:https://alice:***@host/repo"},
		{"rest:https://alice@example.com:secret@host/repo", "rest:https://alice@example.com:***@host/repo"},
		{"rest:https://alice:pa@ss?word@host/repo", "rest:https://alice:***"},
		{"rest:https://alice:pa@ss#word@host/repo", "rest:https://alice:***"},
		{"rest:https://alice:pa?ss@host/repo", "rest:https://alice:***"},
		{"rest:https://alice:pa#ss@host/repo", "rest:https://alice:***"},
		{"rest:https://alice:p@host/repo?token=alice@example.org", "rest:https://alice:***"},
		{"rest:https://alice:pa@ss/word?xyz@host/repo", "rest:https://alice:***"},
		{"rest:https://alice:pa@ss/word#xyz@host/repo", "rest:https://alice:***"},
		{"sftp:user:secret@host:/srv/restic", "sftp:user:***@host:/srv/restic"},
		{"s3:host/bucket?token=hidden", "s3:host/bucket"},
		{"azure:store:/backup#hidden", "azure:store:/backup"},
		{"rest:https://alice@host/repo", "rest:https://alice@host/repo"},
		{"sftp:user@host:/srv/restic", "sftp:user@host:/srv/restic"},
	}
	for _, c := range cases {
		if got := redactRepoURL(c.in); got != c.want {
			t.Errorf("redactRepoURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestProjectRedactsRepoPassword(t *testing.T) {
	s := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "dest"},
		Data: map[string][]byte{
			"repo":     []byte("rest:https://u:p@h/r"),
			"password": []byte("x"),
		},
	}
	got := project(s)
	if got.URL != "rest:https://u:***@h/r" {
		t.Errorf("URL = %q, want %q", got.URL, "rest:https://u:***@h/r")
	}
	if !got.HasPassword {
		t.Error("HasPassword = false, want true")
	}
}
