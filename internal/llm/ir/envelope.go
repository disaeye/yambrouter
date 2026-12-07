package ir

// Envelope carries the full context of one client request through the
// pipeline. It is the single object threaded through every stage: decode,
// route, encode, settle, log.
type Envelope struct {
	// Protocol identity
	InFormat  APIFormat `json:"in_format"`
	OutFormat APIFormat `json:"out_format"`

	// Identity and routing
	RequestID     string `json:"request_id"`
	SessionID     string `json:"session_id"`
	OriginalModel string `json:"original_model"` // the model the client asked for
	TargetModel   string `json:"target_model"`   // the model routing resolved to
	APIKeyID      string `json:"api_key_id,omitempty"`

	// Payload
	Request *Request `json:"request,omitempty"`
	Losses  *LossSet `json:"losses,omitempty"`

	// Meta is runtime metadata. It never enters the IR and is never sent
	// upstream. Keys are namespaced by their producer (e.g. "auth.*",
	// "quota.*", "routing.*").
	Meta map[string]any `json:"-"`
}

// NewEnvelope creates an envelope for a client request.
func NewEnvelope(in APIFormat, req *Request) *Envelope {
	return &Envelope{
		InFormat: in,
		Request:  req,
		Losses:   &LossSet{},
		Meta:     map[string]any{},
	}
}

// MetaSet stores a namespaced metadata value.
func (e *Envelope) MetaSet(key string, v any) {
	if e.Meta == nil {
		e.Meta = map[string]any{}
	}
	e.Meta[key] = v
}

// MetaGet reads a namespaced metadata value.
func (e *Envelope) MetaGet(key string) (any, bool) {
	if e.Meta == nil {
		return nil, false
	}
	v, ok := e.Meta[key]
	return v, ok
}
