package routes

import "testing"

func TestIsBotUserAgent(t *testing.T) {
	bots := []string{
		"Bytespider; spider-feedback@bytedance.com",
		"OAI-SearchBot/1.4; +https://openai.com/searchbot",
		"Mozilla/5.0 (compatible; Googlebot/2.1)",
		"SomeRandomCrawler/1.0",
	}
	for _, ua := range bots {
		if !isBotUserAgent(ua) {
			t.Errorf("isBotUserAgent(%q) = false, want true", ua)
		}
	}
	humans := []string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Version/17.0 Mobile/15E148 Safari/604.1",
		"",
	}
	for _, ua := range humans {
		if isBotUserAgent(ua) {
			t.Errorf("isBotUserAgent(%q) = true, want false", ua)
		}
	}
}

func TestIsStaticPath(t *testing.T) {
	static := []string{"/public/js/uutispuro.js", "/public/css/a.css", "/favicon.ico", "/serviceworker.js", "/sitemap.xml", "/robots.txt", "/ads.txt"}
	for _, p := range static {
		if !isStaticPath(p) {
			t.Errorf("isStaticPath(%q) = false, want true", p)
		}
	}
	reads := []string{"/fi", "/en/0", "/go/abc", "/api/click/abc", "/fi/category/talous/0"}
	for _, p := range reads {
		if isStaticPath(p) {
			t.Errorf("isStaticPath(%q) = true, want false", p)
		}
	}
}
