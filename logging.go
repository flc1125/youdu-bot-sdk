package youdubot

import (
	"cmp"
	"context"
	"log/slog"
)

// log writes a diagnostic if a logger was configured. Do not call it with
// c.mu held, because the logger may use the client.
func (c *Client) log(level slog.Level, message string, args ...any) {
	if c.cfg.logger != nil {
		c.cfg.logger.Log(context.Background(), level, message, args...)
	}
}

// alert reports a problem that would otherwise go unnoticed. Unlike other
// diagnostics, it falls back to the default logger if none was configured.
func (c *Client) alert(level slog.Level, message string, args ...any) {
	cmp.Or(c.cfg.logger, slog.Default()).Log(context.Background(), level, message, args...)
}
