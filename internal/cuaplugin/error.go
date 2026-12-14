package cuaplugin

// New error codes introduced by the optional cua-driver plugin. Existing
// computer.act failures keep their old envelope ({"error":"..."}).
const (
	CodeUnavailable = "CUA_UNAVAILABLE"
	CodeNotFound    = "ELEMENT_NOT_FOUND"
	CodeAmbiguous   = "ELEMENT_AMBIGUOUS"
	CodeStale       = "ELEMENT_STALE"
	CodeTimeout     = "CUA_TIMEOUT"
)

// Frame is a window-local rectangle. The cua-driver returns frame as
// {x,y,width,height}; Talon exposes the compact {x,y,w,h} shape.
type Frame struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// WindowInfo identifies the exact window a snapshot/action belongs to.
type WindowInfo struct {
	PID      int    `json:"pid"`
	WindowID int64  `json:"window_id"`
	Title    string `json:"title"`
}

// Element is Talon's trimmed view of one cua-driver element row.
type Element struct {
	Index   int      `json:"index"`
	Token   string   `json:"token,omitempty"`
	Role    string   `json:"role,omitempty"`
	Label   string   `json:"label,omitempty"`
	Frame   *Frame   `json:"frame,omitempty"`
	Value   string   `json:"value,omitempty"`
	Actions []string `json:"actions,omitempty"`
}

// Error is a structured plugin error. Error() returns the bare code so the
// existing executor envelope keeps its {"error":"CODE"} convention; the extra
// fields are attached by executor.jsonResult through ErrorFields.
type Error struct {
	Code       string    `json:"code"`
	Detail     string    `json:"detail,omitempty"`
	Candidates []Element `json:"candidates,omitempty"`
	Elements   []string  `json:"elements,omitempty"`
	Stderr     string    `json:"stderr,omitempty"`
}

func (e *Error) Error() string { return e.Code }

// ErrorFields implements the optional interface executor.jsonResult checks.
// It must not return the "error" key: that key is filled with Error().
func (e *Error) ErrorFields() map[string]any {
	fields := map[string]any{"code": e.Code}
	if e.Detail != "" {
		fields["detail"] = e.Detail
	}
	if len(e.Candidates) > 0 {
		fields["candidates"] = e.Candidates
	}
	if len(e.Elements) > 0 {
		fields["elements"] = e.Elements
	}
	if e.Stderr != "" {
		fields["stderr"] = e.Stderr
	}
	return fields
}

func pluginError(code, detail string) *Error {
	return &Error{Code: code, Detail: detail}
}
