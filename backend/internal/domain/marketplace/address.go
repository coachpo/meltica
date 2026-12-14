package marketplace

import (
	"encoding/hex"
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

var (
	// ErrAddress never repeats an address, which could contain a credential.
	ErrAddress = errors.New("use an HTTPS, SSH, user@host:path or absolute file:/// repository without credentials, query or fragment")
	// ErrRef reports an invalid branch, tag or commit selector.
	ErrRef  = errors.New("invalid Git branch, tag or commit")
	scpForm = regexp.MustCompile(`^([^@:/]+)@(\[[^]]+\]|[^@:/]+):(.+)$`)
)

// Transport returns the single protocol to allow for a fetch. HTTPS
// authentication belongs in the scoped credential helper, never in the URL.
func Transport(raw string) (string, error) {
	if raw == "" || !utf8.ValidString(raw) || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "?#\\") || strings.ContainsFunc(raw, unicode.IsControl) {
		return "", ErrAddress
	}
	if !strings.Contains(raw, "://") {
		if parts := scpForm.FindStringSubmatch(raw); parts != nil && !strings.ContainsFunc(parts[1]+parts[2], unicode.IsSpace) && !strings.HasPrefix(parts[1], "-") && !strings.HasPrefix(parts[2], "-") {
			return "ssh", nil
		}
		return "", ErrAddress
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || strings.ContainsFunc(u.Path, unicode.IsControl) || strings.HasPrefix(u.Hostname(), "-") || strings.HasSuffix(u.Host, ":") {
		return "", ErrAddress
	}
	if port := u.Port(); port != "" {
		if value, err := strconv.ParseUint(port, 10, 16); err != nil || value == 0 {
			return "", ErrAddress
		}
	}
	if strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(u.Hostname())
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", ErrAddress
		}
	}
	switch u.Scheme {
	case "https":
		if u.Hostname() != "" && u.User == nil {
			return u.Scheme, nil
		}
	case "ssh":
		login := u.User.Username()
		_, password := u.User.Password()
		if u.Hostname() != "" && !password && (u.User == nil || login != "") && !strings.HasPrefix(login, "-") && !strings.ContainsAny(login, ":@/\\") && !strings.ContainsFunc(login, unicode.IsSpace) && !strings.ContainsFunc(login, unicode.IsControl) {
			return u.Scheme, nil
		}
	case "file":
		if u.Host == "" && u.User == nil && strings.HasPrefix(strings.ToLower(raw), "file:///") && strings.HasPrefix(u.Path, "/") {
			return u.Scheme, nil
		}
	}
	return "", ErrAddress
}

// ObjectFormat recognizes full Git object names, not abbreviated hashes.
func ObjectFormat(value string) string {
	if len(value) != 40 && len(value) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(value); err != nil {
		return ""
	}
	if len(value) == 40 {
		return "sha1"
	}
	return "sha256"
}

// ValidRef admits only exact names, not rev expressions or refspecs.
// Short names are disambiguated on the first operator-initiated sync.
func ValidRef(ref string) bool {
	if ref == "" || ref == "HEAD" || ObjectFormat(ref) != "" {
		return true
	}
	if strings.HasPrefix(ref, "refs/") {
		if !strings.HasPrefix(ref, "refs/heads/") && !strings.HasPrefix(ref, "refs/tags/") {
			return false
		}
		ref = strings.SplitN(ref, "/", 3)[2]
	}
	if !utf8.ValidString(ref) || strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "+") || strings.ContainsAny(ref, " ~^:?*[\\") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.HasSuffix(ref, ".") || strings.ContainsFunc(ref, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// ValidGit checks provenance independently of the current list of sources.
func (o Origin) ValidGit() bool {
	if o.Kind != "git" || len(o.ID) != 36 || uuid.Validate(o.ID) != nil || !CheckDisplayName(o.Name) || ObjectFormat(o.Commit) == "" || o.Commit != strings.ToLower(o.Commit) {
		return false
	}
	_, err := Transport(o.RepositoryURL)
	return err == nil && ValidRef(o.Ref) && (o.Ref == "HEAD" || strings.HasPrefix(o.Ref, "refs/") || strings.EqualFold(o.Ref, o.Commit))
}
