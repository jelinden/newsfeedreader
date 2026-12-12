# Newsfeedreader

A small RSS news aggregator (fi/en) built with [echo](https://echo.labstack.com) and MongoDB.

## Prerequisites

- Go 1.26+
- MongoDB (with data populated by the rss fetcher)

No other toolchain is needed: css and js are minified by `cmd/assets`, which is
part of the module.

Set the database credentials in the environment (see `mongo-url.sh`), either
directly:

```sh
export MONGO_URL="mongodb://user:password@127.0.0.1:27017/news"
```

or as `MONGO_USER` and `MONGO_PASSWORD`, in which case `MONGO_HOST`
(default `192.168.0.1`) and `MONGO_PORT` (default `27017`) are also honoured.

The app exits at startup if the database is unreachable.

## Build and run

```sh
go build -mod=vendor && ./newsfeedreader
```

Then open http://localhost:1300/fi

Two scripts wrap that flow:

- `start-local.sh` rebuilds the assets, builds and runs in the foreground.
- `start-prod.sh` is the production entry point: same build steps, then it
  restarts the detached process and polls `http://127.0.0.1:1300/fi` until the
  app answers, exiting non-zero and tailing `news.log` when it never does.
  Assets and the binary are built *before* the running process is stopped, so a
  compile error leaves the old instance serving.

`docker.sh` builds and runs the container image.

## Assets

Templates reference `public/css/uutispuro.css` and `public/js/uutispuro.js`; the
manifest maps those names to fingerprinted files that are built from the sources
listed in `assets.json`:

```sh
./minify.sh              # purge unused css, minify, rewrite manifest.json
./minify.sh -check       # fail if the committed artifacts are out of date
./minify.sh -purge=false # keep every css selector
```

Unused css selectors are dropped by scanning `public/html` and `public/js` for
class and id names. The match is deliberately loose (a selector survives if any
of its names appears anywhere) and the build refuses to publish a stylesheet
that lost most of its bytes, so a bad purge shows up as a failed command instead
of an unstyled site.

## Click tracking

Every news title link points at `/go/<id>` instead of straight at the article.
That endpoint is where the clicks are caught, and it works two ways so a click
is recorded even when one path is unavailable:

- **Server side (`/go/<id>`).** The link is clicked inside uutispuro, the
  request hits this endpoint, the click is written to the database, and the
  visitor is redirected (302) to the article. No JavaScript is involved, so it
  works with JS disabled and with ad blockers; the redirect is `no-store`, so
  a cached answer cannot skip the recording on the next click.
- **Client side (`/api/click/<id>`).** `public/js/uutispuro.js` sends a
  `navigator.sendBeacon` (with an image-request fallback) for links that do
  *not* go through `/go/` - links that still point straight at the article.
  Links that go through `/go/` are deliberately not beaconed, because the
  server already recorded them and a beacon would count the click twice. The
  beacon carries the page the click happened on and `document.referrer` as
  query parameters, so the event says where inside the site the visitor was.

Both paths write the same two things:

1. an increment of the `clicks` counter on the news item in `newscollection`
   (what the "most read" lists read), and
2. a detail document in the `clickcollection`, one per click, with the item
   snapshot (title, link, source, language, category), the UTC timestamp, how
   the click was captured (`via: server|client`), the uutispuro page and
   referrer, and the visitor's user agent and IP (both truncated).

The `clickcollection` is what the analytics page in **rssfetcher** reads; see
that project's README for the page itself. Recording a click is best effort:
a database failure is logged and the visitor still gets the article.

Both endpoints are rate limited per IP (the `/go/` group more generously than
the api group, because clicking through a page of titles is exactly the
traffic it exists for).

## Test

```sh
go test -race -mod=vendor ./...
```
