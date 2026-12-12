package routes

import (
	"context"
	"log"
	"net/http"
	"strings"

	"github.com/jelinden/newsfeedreader/app/service"
	"github.com/labstack/echo/v4"
)

// botMarkers flag a user agent as a crawler. Kept narrow on purpose: a human
// browser's agent should never contain these. This is the write-side cut used
// to spend a bot's daily budget; the analytics page keeps a richer named
// breakdown of its own.
var botMarkers = []string{
	"bot", "spider", "crawl", "slurp", "scrape", "searchbot", "indexer",
	"archive", "scanner", "checker", "harvest", "fetcher",
}

// isBotUserAgent reports whether a user agent looks like a crawler.
func isBotUserAgent(ua string) bool {
	lower := strings.ToLower(ua)
	for _, marker := range botMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// isStaticPath reports whether a path is an asset that should not spend any
// request budget (css, js, images, the service worker and the like).
func isStaticPath(path string) bool {
	return strings.HasPrefix(path, "/public/") ||
		path == "/favicon.ico" ||
		path == "/serviceworker.js" ||
		path == "/sitemap.xml" ||
		path == "/robots.txt" ||
		path == "/ads.txt"
}

// limitExceeded is the page an over-budget bot - or a blocked IP - is shown.
// 429 tells a well-behaved crawler to back off; the body states the reason.
func limitExceeded(c echo.Context) error {
	return c.String(http.StatusTooManyRequests,
		"429 Too Many Requests - the daily request limit for this client is exceeded. It resets tomorrow.")
}

// countBlocked records that a request from a crawler was turned away, so the
// analytics can show how many requests each client was refused. Best effort:
// a failed counter must never change the response.
func countBlocked(ctx context.Context, mongo *service.Mongo, ua string) {
	if !isBotUserAgent(ua) {
		return
	}
	if _, err := mongo.CountRequest(ctx, "blockedbot:"+ua); err != nil {
		_ = err
	}
}

// BotLimit returns middleware that spends each client's daily request budget
// and enforces the operator's block list:
//
//   - a blocked IP is answered with the limit page on every request;
//   - a crawler is given `limit` reads per UTC day; past that it gets the
//     limit page until the day rolls over;
//   - every counted request also bumps the per-IP counter the analytics
//     top-IP table reads, so the operator can see who is hitting the site.
//
// Static assets and the websocket feed are not counted: they are not "reads"
// and would otherwise dominate both the budget and the table.
func BotLimit(mongo *service.Mongo, limit int) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			// No database (a bare test app, or a boot before the connection is
			// up): there is no budget and no block list to consult, so serve
			// rather than fail every request.
			if mongo.Client == nil {
				return next(c)
			}

			path := c.Request().URL.Path
			if isStaticPath(path) || strings.HasPrefix(path, "/ws/") {
				return next(c)
			}

			ip := c.RealIP()
			ctx := c.Request().Context()
			ua := c.Request().UserAgent()

			if mongo.IsBlockedIP(ctx, ip) {
				log.Printf("ratelimit: 429 blocked ip %s -> %s", ip, path)
				countBlocked(ctx, mongo, ua)
				return limitExceeded(c)
			}

			if isBotUserAgent(ua) {
				n, err := mongo.CountRequest(ctx, "bot:"+ua)
				if err != nil {
					// A counter failure must not take the site down; serve
					// the request rather than block everyone on a DB blip.
					return next(c)
				}
				if n > int64(limit) {
					log.Printf("ratelimit: 429 bot over budget (%d of %d today) ua=%q ip=%s -> %s", n, limit, ua, ip, path)
					countBlocked(ctx, mongo, ua)
					return limitExceeded(c)
				}
			}

			// Best effort: the top-IP table is a nicety, never a gate.
			if _, err := mongo.CountRequest(ctx, "ip:"+ip); err != nil {
				// Logged by the caller's access log; not worth failing here.
				_ = err
			}
			return next(c)
		}
	}
}
