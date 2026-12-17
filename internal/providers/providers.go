package providers

import (
	"net/http"
	"time"

	"github.com/omarys/labrador/internal/httpclient"
	"github.com/omarys/labrador/internal/provider"
	"github.com/omarys/labrador/internal/providers/freewebnovel"
	"github.com/omarys/labrador/internal/providers/mangadex"
	"github.com/omarys/labrador/internal/providers/mangakatana"
	"github.com/omarys/labrador/internal/providers/mangapill"
	"github.com/omarys/labrador/internal/providers/mvlempyr"
	"github.com/omarys/labrador/internal/providers/novelarchive"
	"github.com/omarys/labrador/internal/providers/novelping"
	"github.com/omarys/labrador/internal/providers/readcomicsonline"
	"github.com/omarys/labrador/internal/providers/readnovelfull"
	"github.com/omarys/labrador/internal/providers/webtoons"
	"github.com/omarys/labrador/internal/providers/weebcentral"
	"github.com/omarys/labrador/internal/providers/xoxocomic"
)

// RegisterAll registers all public and local private providers into the registry.
func RegisterAll(reg *provider.Registry, client *http.Client) {
	if client == nil {
		client = httpclient.NewStealthClient(30 * time.Second)
	}
	_ = reg.Register(mangapill.New(client))
	_ = reg.Register(mangadex.New(client))
	_ = reg.Register(mangakatana.New(client))
	_ = reg.Register(readcomicsonline.New(client))
	_ = reg.Register(xoxocomic.New(client))
	_ = reg.Register(weebcentral.New(client))
	_ = reg.Register(webtoons.New(client))
	_ = reg.Register(novelping.New(client))
	_ = reg.Register(novelarchive.New(client))
	_ = reg.Register(readnovelfull.New(client))
	_ = reg.Register(mvlempyr.New(client))
	_ = reg.Register(freewebnovel.New(client))

	registerPrivate(reg, client)
}
