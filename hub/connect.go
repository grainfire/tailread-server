package hub

import (
	"encoding/json"
	"net/http"
)

// identify lets tailread setup tell this hub apart from other services.
func identify(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"service": "tailread"})
}

// connect shows the address this request used. Tailscale Serve keeps the original host.
func connect(scheme string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page(w, 200, "connect.html", scheme+"://"+r.Host)
	}
}
