package browser

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Subresource Integrity: the hashes a page expects of a script, style sheet
// or fetch() response. A response that has none of them is not used.

var integrityStrength = map[string]int{"sha256": 1, "sha384": 2, "sha512": 3}

// parseIntegrity parses integrity metadata: the hashes of the strongest
// algorithm that it names. Without any that is known nothing is checked.
func parseIntegrity(metadata string) []cspHash {
	var out []cspHash
	for _, t := range strings.Fields(metadata) {
		t, _, _ = strings.Cut(t, "?") // (options)
		alg, sum, ok := strings.Cut(t, "-")
		alg = strings.ToLower(alg)
		if !ok || sum == "" || integrityStrength[alg] == 0 {
			continue
		}
		h := cspHash{alg, standardBase64(sum)}
		switch {
		case len(out) == 0 || out[0].alg == alg:
			out = append(out, h)
		case integrityStrength[alg] > integrityStrength[out[0].alg]:
			out = []cspHash{h}
		}
	}
	return out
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
	sum := hashOf(want[0].alg, body)
	if slices.ContainsFunc(want, func(h cspHash) bool { return h.sum == sum }) {
		return nil
	}
	return integrityError(fmt.Sprintf("Failed to find a valid digest in the 'integrity' attribute for resource '%s' with computed %s integrity '%s'. The resource has been blocked.",
		u, strings.Replace(strings.ToUpper(want[0].alg), "SHA", "SHA-", 1), sum))
}
