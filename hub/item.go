package hub

type Item struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	SourceURL   string   `json:"source_url,omitempty"`
	SourceAgent string   `json:"source_agent,omitempty"`
	Note        string   `json:"note,omitempty"`
	Status      string   `json:"status"`
	Favorite    bool     `json:"favorite"`
	Tags        []string `json:"tags"`
	BodySHA256  string   `json:"body_sha256,omitempty"`
	BodyBytes   int64    `json:"body_bytes"`
	RequestID   string   `json:"request_id,omitempty"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

const MaxBody = 32 << 20
