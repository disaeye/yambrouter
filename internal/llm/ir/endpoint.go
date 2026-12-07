package ir

// Endpoint declares one outbound capability surface of a provider: which wire
// protocol it speaks, and optionally where. A provider may expose several,
// which is what makes mixed-protocol routing possible.
type Endpoint struct {
	// Format is the wire protocol served by this endpoint.
	Format APIFormat `json:"api_format"`
	// Path overrides the codec's default path when non-empty. It must be a
	// path, not a full URL.
	Path string `json:"path,omitempty"`
	// Transport selects the wire transport ("http" by default).
	Transport string `json:"transport,omitempty"`
}

// EndpointFor is a convenience for building a single-endpoint surface.
func EndpointFor(f APIFormat) Endpoint { return Endpoint{Format: f} }

// SupportsFormat reports whether the endpoint list advertises a format.
func SupportsFormat(endpoints []Endpoint, f APIFormat) bool {
	for _, e := range endpoints {
		if e.Format == f {
			return true
		}
	}
	return false
}

// FormatsOf returns the distinct formats in an endpoint list, preserving order.
func FormatsOf(endpoints []Endpoint) []APIFormat {
	seen := map[APIFormat]struct{}{}
	var out []APIFormat
	for _, e := range endpoints {
		if e.Format == "" {
			continue
		}
		if _, ok := seen[e.Format]; ok {
			continue
		}
		seen[e.Format] = struct{}{}
		out = append(out, e.Format)
	}
	return out
}
