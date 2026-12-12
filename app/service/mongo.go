package service

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jelinden/newsfeedreader/app/domain"
	"github.com/jelinden/newsfeedreader/app/util"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type M map[string]interface{}
type S []M

const (
	dbName       = "news"
	collection   = "newscollection"
	fetchTimeout = 5 * time.Second

	// clickCollection holds one document per recorded click (see
	// domain.ClickEvent). The counter on the news item stays the fast path
	// for the "most read" lists; this collection is the detail behind it.
	clickCollection = "clickcollection"

	// requestCountCollection holds daily per-key request counters, keyed as
	// "ip:<addr>" (for the top-IP table) or "bot:<user agent>" (for the daily
	// bot budget). Counters are per UTC day, so a bot's budget resets each day.
	requestCountCollection = "requestcountcollection"

	// blockedIPCollection lists IPs the operator has blocked from the site; a
	// blocked IP gets the same "limit exceeded" page an over-budget bot does.
	blockedIPCollection = "blockedipcollection"

	// clickTimeout bounds the writes of one click. A click is a navigation:
	// it must not hang on a slow database, and a click that cannot be stored
	// must not break the redirect either, so the budget is short and the
	// caller treats a failure as best effort.
	clickTimeout = 3 * time.Second

	// Bounds on the free text fields of a click event. A User-Agent or
	// Referer header can be arbitrarily long; the analytics page only ever
	// shows the beginning of them, and no single click should be able to
	// bloat the collection.
	maxUserAgentLen = 200
	maxReferrerLen  = 300
	maxPageLen      = 200
	maxIPLen        = 45
)

type Mongo struct {
	Client *mongo.Client

	mostReadCache       map[string][]domain.RSS
	mostReadCacheExpiry map[string]time.Time
	mostReadCacheTTL    time.Duration
	mostReadCacheMutex  sync.RWMutex
}

// NewMongo connects to MongoDB and verifies the connection with a ping.
// A non-nil error means the application cannot serve any data.
func NewMongo(mongoAddress string) (*Mongo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// v2's Connect is lazy: it validates the options and returns, and the
	// first real contact with the server is the ping below. There is no ctx
	// parameter to bound any connection attempt (that was a v1 thing).
	client, err := mongo.Connect(options.Client().ApplyURI(mongoAddress))
	if err != nil {
		return nil, fmt.Errorf("mongo connect: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		return nil, fmt.Errorf("mongo ping: %w", err)
	}

	m := &Mongo{
		Client:              client,
		mostReadCache:       make(map[string][]domain.RSS),
		mostReadCacheExpiry: make(map[string]time.Time),
		mostReadCacheTTL:    1 * time.Minute,
	}
	go m.createIndexes()
	return m, nil
}

func (m *Mongo) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.Client.Disconnect(ctx); err != nil {
		log.Println("mongo disconnect error:", err)
	}
}

func (m *Mongo) collection() *mongo.Collection {
	return m.Client.Database(dbName).Collection(collection)
}

func (m *Mongo) clicks() *mongo.Collection {
	return m.Client.Database(dbName).Collection(clickCollection)
}

// col returns an arbitrary collection in the news database.
func (m *Mongo) col(name string) *mongo.Collection {
	return m.Client.Database(dbName).Collection(name)
}

// createIndexes creates the query indexes, retrying for a bounded period so a
// slow-to-start database does not leave the deployment without indexes.
func (m *Mongo) createIndexes() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	indexes := []mongo.IndexModel{
		{Keys: bson.D{{Key: "language", Value: 1}, {Key: "pubDate", Value: -1}}},
		{Keys: bson.D{{Key: "language", Value: 1}, {Key: "category.categoryName", Value: 1}}},
		{Keys: bson.D{{Key: "language", Value: 1}, {Key: "rssSource", Value: 1}}},
		{Keys: bson.D{{Key: "language", Value: 1}, {Key: "pubDate", Value: -1}, {Key: "clicks", Value: -1}}},
	}

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		_, err := m.collection().Indexes().CreateMany(ctx, indexes)
		if err == nil {
			break
		}
		select {
		case <-ctx.Done():
			log.Println("failed to create indexes:", err)
			return
		case <-ticker.C:
		}
	}

	// The text index backs $text searches. It is created separately because
	// MongoDB allows only one text index per collection.
	//
	// The clickcollection indexes are deliberately not created here: this app
	// only ever writes click events, and rssfetcher - the only reader (the
	// analytics page) - owns and creates them.
	m.ensureTextIndex(ctx)
}

// textLanguageOverride points MongoDB at a field that does not exist in our
// documents. Without it MongoDB interprets the document's "language" field
// ("fi"/"en") as an analyzer name; those are not valid MongoDB language names,
// which makes text indexing unreliable on recent servers.
const textLanguageOverride = "mongoTextLanguage"

const textIndexName = "news_text"

// indexKeyIsText reports whether an index's key specification is a text index:
// MongoDB marks one with a "_fts" field. The key document arrives as a bson.D
// when the driver decodes it - the v2 driver decodes embedded documents into
// ordered element lists, where the v1 driver produced maps - so both shapes are
// checked, and the detection does not depend on which one it happens to be.
func indexKeyIsText(key any) bool {
	switch k := key.(type) {
	case bson.D:
		for _, elem := range k {
			if elem.Key == "_fts" {
				return true
			}
		}
	case bson.M:
		if _, ok := k["_fts"]; ok {
			return true
		}
	}
	return false
}

// ensureTextIndex creates the text index only when the collection has none.
// An existing text index is never dropped or replaced: production has
// rssTitle_text_rssDesc_text serving live traffic, and rebuilding a text index
// on a large collection is expensive and temporarily breaks search. Set
// NEWS_REPLACE_TEXT_INDEX=true to migrate deliberately.
func (m *Mongo) ensureTextIndex(ctx context.Context) {
	desired := mongo.IndexModel{
		Keys: bson.D{
			{Key: "rssTitle", Value: "text"},
			{Key: "rssDesc", Value: "text"},
		},
		Options: options.Index().
			SetName(textIndexName).
			SetDefaultLanguage("english").
			SetLanguageOverride(textLanguageOverride),
	}

	existing, err := m.collection().Indexes().List(ctx)
	if err != nil {
		log.Println("failed to list indexes:", err)
		return
	}
	defer existing.Close(ctx)

	var specs []bson.M
	if err := existing.All(ctx, &specs); err != nil {
		log.Println("failed to decode index specs:", err)
		return
	}

	replace := os.Getenv("NEWS_REPLACE_TEXT_INDEX") == "true"
	for _, spec := range specs {
		if !indexKeyIsText(spec["key"]) {
			continue
		}
		name, _ := spec["name"].(string)
		if name == textIndexName && !replace {
			return // our index is already in place
		}
		if !replace {
			log.Printf("keeping existing text index %q; set NEWS_REPLACE_TEXT_INDEX=true to rebuild it", name)
			return
		}
		if err := m.collection().Indexes().DropOne(ctx, name); err != nil {
			log.Println("failed to drop text index", name, ":", err)
			return
		}
		log.Println("dropped text index", name, "(NEWS_REPLACE_TEXT_INDEX=true)")
		break
	}

	if _, err := m.collection().Indexes().CreateOne(ctx, desired); err != nil {
		log.Println("failed to create text index:", err)
		return
	}
	log.Println("indexes created successfully")
}

func (m *Mongo) FetchRssItems(lang string, page int, count int) []domain.RSS {
	query := M{
		"language":              lang,
		"category.categoryName": M{"$nin": []string{"Mobiili", "Blogs"}},
	}
	result := m.query(query, page, count)
	if lang == "en" {
		result = util.AddCategoryEnNames(result)
	}
	return result
}

func (m *Mongo) FetchRssItemsByCategory(lang string, category string, page int, count int) []domain.RSS {
	query := M{
		"language":              lang,
		"category.categoryName": category,
	}
	result := m.query(query, page, count)
	if lang == "en" {
		result = util.AddCategoryEnNames(result)
	}
	return result
}

func (m *Mongo) FetchRssItemsBySource(lang string, source string, page int, count int) []domain.RSS {
	query := M{
		"language":  lang,
		"rssSource": source,
	}
	result := m.query(query, page, count)
	if lang == "en" {
		result = util.AddCategoryEnNames(result)
	}
	return result
}

// MostReadWeekly returns the most clicked news of the past week. The result
// set is cached per language (the cache key has no page component, so this
// always returns the top `count` items); every caller receives its own deep
// copy so concurrent requests never share - and mutate - the same items.
func (m *Mongo) MostReadWeekly(lang string, count int) []domain.RSS {
	result, cached := m.cacheGet(lang)
	if !cached {
		result = m.fetchMostReadWeekly(lang, count)
		m.cacheSet(lang, result)
	}

	out := copyRSS(result)
	if lang == "en" {
		out = util.AddCategoryEnNames(out)
	}
	return out
}

func (m *Mongo) fetchMostReadWeekly(lang string, count int) []domain.RSS {
	dateTo := time.Now()
	dateFrom := dateTo.AddDate(0, 0, -7)
	query := M{
		"language": lang,
		"pubDate":  M{"$gt": dateFrom, "$lt": dateTo},
	}
	limit := int64(count)
	findOptions := options.Find().
		SetLimit(limit).
		SetSort(bson.D{{Key: "clicks", Value: -1}, {Key: "pubDate", Value: -1}})

	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()

	result := []domain.RSS{}
	cursor, err := m.collection().Find(ctx, query, findOptions)
	if err != nil {
		log.Println("mostReadWeekly query failed:", err)
		return result
	}
	defer cursor.Close(ctx)
	if err := cursor.All(ctx, &result); err != nil {
		log.Println("mostReadWeekly decode failed:", err)
		return []domain.RSS{}
	}
	return result
}

func (m *Mongo) cacheGet(key string) ([]domain.RSS, bool) {
	m.mostReadCacheMutex.RLock()
	defer m.mostReadCacheMutex.RUnlock()

	result, exists := m.mostReadCache[key]
	if !exists || time.Now().After(m.mostReadCacheExpiry[key]) {
		return nil, false
	}
	return result, true
}

func (m *Mongo) cacheSet(key string, result []domain.RSS) {
	m.mostReadCacheMutex.Lock()
	defer m.mostReadCacheMutex.Unlock()

	m.mostReadCache[key] = result
	m.mostReadCacheExpiry[key] = time.Now().Add(m.mostReadCacheTTL)
}

// copyRSS deep-copies the slice and its items so callers can mutate the
// returned entries without touching the cache.
func copyRSS(items []domain.RSS) []domain.RSS {
	out := make([]domain.RSS, len(items))
	copy(out, items)
	return out
}

// Search runs a mongo $text query. Note that $language must NOT be set here:
// MongoDB applies the *index* default language (see ensureTextIndex) as the
// query analyzer as well, and passing e.g. "finnish" would stem the search
// terms differently from the indexed text and silently return zero hits.
// Exact term matching therefore works for both "fi" and "en" documents.
func (m *Mongo) Search(searchString string, lang string, page int, count int) []domain.RSS {
	query := M{
		"$text":    M{"$search": searchString},
		"language": lang,
	}
	result := m.query(query, page, count)
	if lang == "en" {
		result = util.AddCategoryEnNames(result)
	}
	return result
}

func (m *Mongo) query(query map[string]interface{}, page int, count int) []domain.RSS {
	limit := int64(count)
	skip := int64(page * count)
	findOptions := options.Find().
		SetLimit(limit).
		SetSkip(skip).
		SetSort(bson.D{{Key: "pubDate", Value: -1}})

	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()

	result := []domain.RSS{}
	cursor, err := m.collection().Find(ctx, query, findOptions)
	if err != nil {
		log.Println("query failed:", err)
		return result
	}
	defer cursor.Close(ctx)
	if err := cursor.All(ctx, &result); err != nil {
		log.Println("query decode failed:", err)
		return []domain.RSS{}
	}
	return result
}

// CountRequest increments and returns the daily counter for key, e.g.
// "ip:203.0.113.7" or "bot:Bytespider/1.0". Counters live one UTC day at a
// time, so a bot's budget (and the top-IP table's view of today) resets with
// the day. Returns the count after the increment.
func (m *Mongo) CountRequest(ctx context.Context, key string) (int64, error) {
	day := time.Now().UTC().Format("2006-01-02")

	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()

	var doc struct {
		Count int64 `bson:"count"`
	}
	err := m.col(requestCountCollection).FindOneAndUpdate(ctx,
		bson.M{"key": key, "day": day},
		bson.M{"$inc": bson.M{"count": 1}},
		// Upsert is required: without it FindOneAndUpdate finds no document on
		// the first call for a key, returns ErrNoDocuments and never creates
		// one - so the counter never advances and every caller sees an error
		// (which the rate limiter treats as "serve", i.e. no limit at all).
		options.FindOneAndUpdate().
			SetReturnDocument(options.After).
			SetUpsert(true)).Decode(&doc)
	if err != nil {
		return 0, fmt.Errorf("counting request %q: %w", key, err)
	}
	return doc.Count, nil
}

// IsBlockedIP reports whether the operator has blocked this address.
func (m *Mongo) IsBlockedIP(ctx context.Context, ip string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()

	n, err := m.col(blockedIPCollection).CountDocuments(ctx, bson.M{"ip": ip}, options.Count().SetLimit(1))
	if err != nil {
		log.Println("blocked ip check failed:", err)
		return false
	}
	return n > 0
}

// IsValidID reports whether id can be used as a mongo ObjectID.
func IsValidID(id string) bool {
	_, err := bson.ObjectIDFromHex(id)
	return err == nil
}

// ItemByID loads one news item by its hex object id. It is used by the click
// endpoints, which know the id of the clicked title but need its link (and a
// snapshot of its fields) to record the click.
func (m *Mongo) ItemByID(id string) (domain.RSS, error) {
	itemId, err := bson.ObjectIDFromHex(id)
	if err != nil {
		return domain.RSS{}, fmt.Errorf("invalid object id %q: %w", id, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()

	var item domain.RSS
	if err := m.collection().FindOne(ctx, bson.M{"_id": itemId}).Decode(&item); err != nil {
		return domain.RSS{}, fmt.Errorf("loading news item %q: %w", id, err)
	}
	return item, nil
}

// ClickMeta is the request information stored alongside a click event.
type ClickMeta struct {
	// Via is domain.ViaServer (the /go/ redirect) or domain.ViaClient (the
	// beacon in uutispuro.js).
	Via string
	// Page is the uutispuro page the click happened on; the beacon sends it
	// as a query parameter because the server cannot otherwise tell which of
	// the site's pages the visitor was on.
	Page string
	// Referrer falls back to the Referer header when the client sent none.
	Referrer string
	// UserAgent and IP come from the request itself.
	UserAgent string
	IP        string
}

// RecordClick stores one click: a detail document in the click collection and
// an increment of the counter on the news item. The two writes are separate
// (a transaction would need a replica set) and both are best effort - the
// callers redirect or answer regardless, so a lost click is better than a
// broken navigation.
func (m *Mongo) RecordClick(item domain.RSS, meta ClickMeta) error {
	ctx, cancel := context.WithTimeout(context.Background(), clickTimeout)
	defer cancel()

	event := domain.ClickEvent{
		ID:     bson.NewObjectID(),
		ItemID: item.Id,
		Title:  item.RssTitle,
		Link:   item.RssLink,
		Source: item.RssSource,
		// Language and category describe where the title sat on the site.
		Language:  item.Language,
		Category:  item.Category.CategoryName,
		At:        time.Now().UTC(),
		Via:       meta.Via,
		Page:      truncate(meta.Page, maxPageLen),
		Referrer:  truncate(meta.Referrer, maxReferrerLen),
		UserAgent: truncate(meta.UserAgent, maxUserAgentLen),
		IP:        truncate(meta.IP, maxIPLen),
	}

	if _, err := m.clicks().InsertOne(ctx, event); err != nil {
		return fmt.Errorf("click event insert for %s: %w", item.Id.Hex(), err)
	}
	if _, err := m.collection().UpdateOne(ctx,
		bson.D{{Key: "_id", Value: item.Id}},
		M{"$inc": M{"clicks": 1}}); err != nil {
		return fmt.Errorf("click update failed for %q: %w", item.Id.Hex(), err)
	}
	return nil
}

// SaveClick increments the click counter of a news item. It is the fallback
// for a click whose item could not be loaded: the counter is what the site
// shows, so it is still worth moving even when no event document can be
// written.
func (m *Mongo) SaveClick(id string) error {
	itemId, err := bson.ObjectIDFromHex(id)
	if err != nil {
		return fmt.Errorf("invalid object id %q: %w", id, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()

	_, err = m.collection().UpdateOne(ctx,
		bson.D{{Key: "_id", Value: itemId}},
		M{"$inc": M{"clicks": 1}})
	if err != nil {
		return fmt.Errorf("click update failed for %q: %w", id, err)
	}
	return nil
}

// truncate cuts s to at most max bytes without splitting a UTF-8 rune, so the
// stored headers stay readable.
func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
