package browser

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// Subresource Integrity: the hashes a page expects of a script, style sheet
// or fetch() response. A response that has none of them is not used.

var integrityStrength = map[string]int{"sha256": 1, "sha384": 2, "sha512": 3}

// parseIntegrity keeps all supported hashes for CSP and preload
// matching. Only the strongest algorithm decides the response check.
func parseIntegrity(metadata string) []cspHash {
	var out []cspHash
	for token := range strings.FieldsSeq(metadata) {
		token, _, _ = strings.Cut(token, "?")
		alg, value, _ := strings.Cut(token, "-")
		alg = strings.ToLower(alg)
		if integrityStrength[alg] == 0 || value == "" {
			continue
		}
		out = append(out, cspHash{alg, standardBase64(value)})
	}
	return out
}

// A consumer with no integrity requirement can adopt any matching preload,
// even a failed one. Otherwise the sets of algorithms and digests must
// agree. Options on a hash do not participate in the comparison.
func integrityCompatible(loaded, want string) bool {
	if want == "" || loaded == want {
		return true
	}
	digests := func(s string) map[cspHash]struct{} {
		set := map[cspHash]struct{}{}
		for _, h := range parseIntegrity(s) {
			set[h] = struct{}{}
		}
		return set
	}
	return maps.Equal(digests(loaded), digests(want))
}

// integrityError is why a response that does not have the integrity a page
// asks for is refused, as Chrome's console says.
type integrityError string

func (e integrityError) Error() string { return string(e) }

// checkIntegrity checks the body of the response from u against integrity
// metadata. An opaque response fails: its page must not learn what it is.
func checkIntegrity(metadata string, u *url.URL, body []byte, opaque bool) error {
	want := parseIntegrity(metadata)
	if len(want) == 0 {
		return nil
	}
	if opaque {
		return integrityError(fmt.Sprintf("Subresource Integrity: The resource '%s' has an integrity attribute, but the resource requires the request to be CORS enabled to check the integrity, and it is not. The resource has been blocked because the integrity cannot be enforced.", u))
	}
	alg := want[0].alg
	for _, h := range want[1:] {
		if integrityStrength[h.alg] > integrityStrength[alg] {
			alg = h.alg
		}
	}
	sum := hashOf(alg, body)
	if slices.Contains(want, cspHash{alg, standardBase64(sum)}) {
		return nil
	}
	return integrityError(fmt.Sprintf("Failed to find a valid digest in the 'integrity' attribute for resource '%s' with computed %s integrity '%s'. The resource has been blocked.",
		u, strings.Replace(strings.ToUpper(alg), "SHA", "SHA-", 1), sum))
}
