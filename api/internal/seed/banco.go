package seed

import (
	"net"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// hostCompose is the Postgres service name in the development Compose.
const hostCompose = "postgres"

// ValidarBanco accepts only a database on this machine (localhost or a loopback
// IP) or the "postgres" service of the development Compose. It parses the URL
// with the same parser the connection uses (so query parameters like ?host= and
// multiple hosts are seen) and opens no connection. Unix sockets are refused, and
// so is hostaddr: pgx ignores it today, but a future version that dials it would
// bypass the host check.
// The error never carries the URL, which holds the database password.
func ValidarBanco(databaseURL string) error {
	if databaseURL == "" {
		return ErrBanco
	}
	u, err := url.Parse(databaseURL)
	if err != nil || u.Query().Has("hostaddr") {
		return ErrBanco
	}
	cfg, err := pgconn.ParseConfig(databaseURL)
	if err != nil {
		return ErrBanco
	}
	if !hostLocal(cfg.Host) {
		return ErrBanco
	}
	for _, f := range cfg.Fallbacks {
		if !hostLocal(f.Host) {
			return ErrBanco
		}
	}
	return nil
}

func hostLocal(h string) bool {
	if strings.EqualFold(h, "localhost") || strings.EqualFold(h, hostCompose) {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
