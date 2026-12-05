package webapi

// Outcome is the body of a surface write that ran: what the TUI's status
// band would have said about it. A write the workspace refused is a 409 whose
// Error carries the same sentence.
type Outcome struct {
	OK   bool   `json:"ok"`
	Text string `json:"text,omitempty"`
	// ID names what the write made or touched: a stack's id.
	ID string `json:"id,omitempty"`
}

// Doctor is GET /api/doctor: the readiness checklist `gummi doctor --json`
// prints. The deep run (`--deep`, a model turn per role) is POST
// /api/doctor?deep=1, since it spends.
type Doctor struct {
	Ready  bool          `json:"ready"`
	Checks []DoctorCheck `json:"checks"`
}

// DoctorCheck is one readiness item. Status is "ok", "warn" or "fail".
type DoctorCheck struct {
	Name        string `json:"name"`
	Status      string `json:"status"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation,omitempty"`
}

// AgentContext is a context window's occupancy, in tokens.
type AgentContext struct {
	Tokens int64 `json:"tokens"`
	Limit  int64 `json:"limit"`
}

// PushKey is GET /api/push/key: the server's VAPID public key, base64url,
// for PushManager.subscribe's applicationServerKey.
type PushKey struct {
	Key string `json:"key"`
}

// PushSubscription is POST /api/push/subscribe's body — the browser's
// PushSubscription.toJSON(). DELETE /api/push/subscribe needs no body: a
// device has one subscription, and it drops that one.
type PushSubscription struct {
	Endpoint string   `json:"endpoint"`
	Keys     PushKeys `json:"keys"`
	// Expires is the browser's expirationTime: epoch milliseconds, or
	// null for a subscription that does not expire.
	Expires *float64 `json:"expirationTime,omitempty"`
}

// PushKeys are a subscription's encryption keys, base64url.
type PushKeys struct {
	P256dh string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// PushPayload is what a push message carries to the service worker.
type PushPayload struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// URL is the page to open on click: "/#<session id>".
	URL string `json:"url"`
}
