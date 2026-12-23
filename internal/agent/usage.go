package agent

// Usage is what a conversation has used so far, read from its transcripts.
type Usage struct {
	Model   string `json:"model,omitempty"`
	Context int    `json:"context,omitempty"`
	// Window is the context's size in tokens, or 0 when unknown.
	Window int     `json:"window,omitempty"`
	Cost   float64 `json:"cost,omitempty"`
	// LastID and LastCost count a message written over several lines once,
	// and Through keeps history a fork copies into a new transcript from
	// counting again.
	LastID   string  `json:"lastId,omitempty"`
	LastCost float64 `json:"lastCost,omitempty"`
	Through  string  `json:"through,omitempty"`
}
