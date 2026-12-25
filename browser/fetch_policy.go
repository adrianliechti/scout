package browser

// unrestrictedWebImages reports whether a scanner may continue looking
// for images beyond a meta policy without changing the set of HTTP(S)
// origins that can serve the image or redirect to another one.
func unrestrictedWebImages(policies []*cspPolicy) bool {
	for _, policy := range policies {
		if policy.directive("upgrade-insecure-requests", "base-uri") != nil {
			return false
		}
		if d := policy.deciding("img-src"); d != nil && !d.sources.star {
			return false
		}
	}
	return true
}

// A preload can be consumed under the permissions used for its whole
// redirect chain. Meta policies only accumulate during a document's life.
type hintAccess struct {
	policies int
	nonce    string
	dynamic  bool
}

func (c *Context) hintAccess(nonce string, dynamic bool) hintAccess {
	p := c.cspList()
	if len(p) == 0 {
		return hintAccess{}
	}
	return hintAccess{len(p), nonce, dynamic}
}
