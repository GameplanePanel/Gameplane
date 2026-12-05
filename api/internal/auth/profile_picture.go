package auth

import (
	"net/url"
	"strings"
)

// TrustedProfilePicture accepts an absolute HTTPS image on the verified
// issuer's origin. The API never contacts the image host.
func TrustedProfilePicture(issuer, picture string) string {
	if picture == "" || strings.ContainsAny(picture, "\\#") {
		return ""
	}
	origin, err := url.Parse(issuer)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil {
		return ""
	}
	image, err := url.Parse(picture)
	if err != nil || image.Scheme != "https" || image.User != nil || !strings.EqualFold(image.Hostname(), origin.Hostname()) {
		return ""
	}
	port := func(u *url.URL) string {
		if u.Port() == "" {
			return "443"
		}
		return u.Port()
	}
	if port(origin) != port(image) {
		return ""
	}
	return image.String()
}
