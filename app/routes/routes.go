package routes

import (
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/jelinden/newsfeedreader/app/domain"
	"github.com/jelinden/newsfeedreader/app/render"
	"github.com/jelinden/newsfeedreader/app/service"
	"github.com/jelinden/newsfeedreader/app/util"

	"github.com/labstack/echo/v4"
)

const maxPages = 999

// searchTermPattern strips anything that is not a letter (incl. Finnish
// letters), a digit, a space or a hyphen from user-supplied search terms.
// Compiling it once avoids recompiling on every request.
var searchTermPattern = regexp.MustCompile(`[^-a-zåäöA-ZÅÄÖ0-9 ]+`)

// ValidateAndCorrectifySearchTerm sanitizes user input used in mongo queries
// and templates.
func ValidateAndCorrectifySearchTerm(searchString string) string {
	return searchTermPattern.ReplaceAllString(searchString, "")
}

// parsePage returns the page number from a path parameter. An absent
// parameter means the first page (e.g. /fi is /fi/0); invalid, negative or
// absurdly large pages resolve to page 0 with http.StatusBadRequest.
func parsePage(raw string) (int, int) {
	if raw == "" {
		return 0, http.StatusOK
	}
	if page, err := strconv.Atoi(raw); err == nil && page >= 0 && page < maxPages {
		return page, http.StatusOK
	}
	return 0, http.StatusBadRequest
}

func Root(c echo.Context) error {
	lang := "fi"
	if strings.Contains(c.Request().Header.Get("Accept-Language"), "en") {
		lang = "en"
	}
	return c.Redirect(http.StatusFound, "/"+lang)
}

// Index serves the front page of a language, e.g. /fi and /fi/0.
func Index(render *render.Render, lang string) echo.HandlerFunc {
	return func(c echo.Context) error {
		page, status := parsePage(c.Param("page"))
		return render.Index("index_"+lang, lang, page, c, status)
	}
}

// Search serves search results for a language, e.g. /en/search?q=news.
func Search(render *render.Render, lang string) echo.HandlerFunc {
	return func(c echo.Context) error {
		page, status := parsePage(c.Param("page"))
		query := ValidateAndCorrectifySearchTerm(c.FormValue("q"))
		return render.RenderSearch("search_"+lang, lang, query, page, c, status)
	}
}

// Category serves news of a single category, e.g. /fi/category/urheilu/0.
func Category(render *render.Render, lang string) echo.HandlerFunc {
	return func(c echo.Context) error {
		page, status := parsePage(c.Param("page"))
		category := util.ToUpper(ValidateAndCorrectifySearchTerm(c.Param("category")))
		return render.ByCategory("category_"+lang, lang, category, page, c, status)
	}
}

// Source serves news of a single rss source, e.g. /fi/source/yle/0.
func Source(render *render.Render, lang string) echo.HandlerFunc {
	return func(c echo.Context) error {
		page, status := parsePage(c.Param("page"))
		source := util.ToUpper(ValidateAndCorrectifySearchTerm(c.Param("source")))
		return render.BySource("source_"+lang, lang, source, page, c, status)
	}
}

func Login(render *render.Render, lang string) echo.HandlerFunc {
	return func(c echo.Context) error {
		return render.Login("login", lang, c, http.StatusOK)
	}
}

// isHTTPURL reports whether raw is an absolute http or https URL. Anything
// else (a schemeless or protocol-relative "//host", a "javascript:" or
// "data:" URL, a relative path) is not a destination the redirect should send
// a visitor to.
func isHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// clientIP resolves the visitor address. Behind a reverse proxy the direct
// peer is the proxy, so every click would otherwise be recorded as the proxy's
// address; the real client is the one the proxy recorded in X-Forwarded-For.
// That header is only trusted when the peer is a private or loopback address -
// a proxy on the same host or LAN - and ignored when the request arrives from
// the open internet, where a client could forge it.
func clientIP(c echo.Context) string {
	peer := c.RealIP()
	if ip := net.ParseIP(peer); ip != nil && (ip.IsPrivate() || ip.IsLoopback()) {
		headers := c.Request().Header
		for _, header := range []string{"X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP"} {
			if forwarded := firstForwardedFor(headers.Get(header)); forwarded != "" {
				return forwarded
			}
		}
	}
	return peer
}

// firstForwardedFor returns the first usable address of an X-Forwarded-For
// chain, or "" when the header is missing or carries no parsable address.
func firstForwardedFor(header string) string {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part != "" && net.ParseIP(part) != nil {
			return part
		}
	}
	return ""
}

// Click registers a click on a news item. It is the client side half of the
// tracking: uutispuro.js sends this beacon for links that do not go through
// the /go/ redirect (see trackClicks there). The click is stored both as a
// counter increment on the item and as a detail document in the click
// collection, which the analytics page in rssfetcher reads.
func Click(mongo *service.Mongo) echo.HandlerFunc {
	return func(c echo.Context) error {
		id := c.Param("id")
		if !service.IsValidID(id) {
			return c.NoContent(http.StatusBadRequest)
		}
		item, err := mongo.ItemByID(id)
		if err != nil {
			// Without the item there is no snapshot to store, but the counter
			// is still worth moving.
			if saveErr := mongo.SaveClick(id); saveErr != nil {
				log.Println("click save failed:", saveErr)
				return c.NoContent(http.StatusInternalServerError)
			}
			return c.NoContent(http.StatusOK)
		}
		meta := service.ClickMeta{
			Via:       domain.ViaClient,
			Page:      c.QueryParam("page"),
			Referrer:  c.QueryParam("ref"),
			UserAgent: c.Request().UserAgent(),
			IP:        clientIP(c),
		}
		if meta.Referrer == "" {
			meta.Referrer = c.Request().Header.Get("Referer")
		}
		if err := mongo.RecordClick(item, meta); err != nil {
			// The beacon answers nothing the page reads; a click that cannot
			// be stored is logged, not reported to the visitor.
			log.Println("click recording failed:", err)
		}
		return c.NoContent(http.StatusOK)
	}
}

// Go records a click on a news item on the server side and then sends the
// visitor on to the article. Every title link inside uutispuro points here,
// so every click passes through the backend - no JavaScript, no beacon, no
// way for an ad blocker to skip it - and is stored as a detail document
// before the redirect happens.
//
// The redirect is deliberately not cached (no-store): a cached 302 would
// skip this handler on the next click and lose the click.
func Go(mongo *service.Mongo) echo.HandlerFunc {
	return func(c echo.Context) error {
		id := c.Param("id")
		if !service.IsValidID(id) {
			return c.NoContent(http.StatusNotFound)
		}
		item, err := mongo.ItemByID(id)
		if err != nil {
			return c.NoContent(http.StatusNotFound)
		}
		// Only follow http(s) article links. The link comes from a publisher
		// feed, and /go/ must not become an open redirect: a stored
		// "//evil.example" or "javascript:..." link would otherwise be handed
		// straight back as the Location of a redirect on this site.
		if !isHTTPURL(item.RssLink) {
			return c.NoContent(http.StatusNotFound)
		}

		meta := service.ClickMeta{
			Via:       domain.ViaServer,
			Referrer:  c.Request().Header.Get("Referer"),
			UserAgent: c.Request().UserAgent(),
			IP:        clientIP(c),
		}
		if err := mongo.RecordClick(item, meta); err != nil {
			// The visitor gets the article either way; a click that cannot be
			// stored is logged, not turned into an error page.
			log.Println("click recording failed:", err)
		}

		c.Response().Header().Set("Cache-Control", "no-store")
		return c.Redirect(http.StatusFound, item.RssLink)
	}
}
