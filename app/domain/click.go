package domain

import (
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

// How a click reached the backend. The two paths answer the same question
// ("what did the visitor click?") but see different things: the redirect
// endpoint sees every navigation, the beacon only what the browser chose to
// report. Storing the source keeps the two from being confused later on.
const (
	// ViaServer is a click recorded by the /go/<id> redirect: the link was
	// clicked inside uutispuro and the backend sent the visitor on to the
	// article. This is the reliable path - it works without JavaScript.
	ViaServer = "server"
	// ViaClient is a click reported by the beacon in uutispuro.js, used for
	// links that still point straight at the article and so never reach the
	// redirect endpoint.
	ViaClient = "client"
)

// ClickEvent is one recorded click on a news title. The old system only kept
// the counter on the item itself; this keeps the click itself, with everything
// known about it, so the analytics page in rssfetcher can answer more than
// "how often".
type ClickEvent struct {
	ID     primitive.ObjectID `json:"id" bson:"_id"`
	ItemID primitive.ObjectID `json:"itemId" bson:"itemId"`

	// A snapshot of the item as it was when it was clicked. The item document
	// can be re-fetched and edited; the click still belongs to the title the
	// visitor actually saw.
	Title    string `json:"title" bson:"title"`
	Link     string `json:"link" bson:"link"`
	Source   string `json:"source" bson:"source"`
	Language string `json:"language" bson:"language"`
	Category string `json:"category" bson:"category"`

	// At is when the click happened, in UTC.
	At time.Time `json:"at" bson:"at"`

	// Via is ViaServer or ViaClient.
	Via string `json:"via" bson:"via"`

	// Page is the uutispuro page the click happened on (e.g. /fi/0), and
	// Referrer the Referer header or document.referrer the request carried.
	// Together they say where inside the site the visitor was.
	Page     string `json:"page,omitempty" bson:"page,omitempty"`
	Referrer string `json:"referrer,omitempty" bson:"referrer,omitempty"`

	// UserAgent and IP describe the visitor. Both are truncated before they
	// are stored (see service.truncate).
	UserAgent string `json:"userAgent,omitempty" bson:"userAgent,omitempty"`
	IP        string `json:"ip,omitempty" bson:"ip,omitempty"`
}
