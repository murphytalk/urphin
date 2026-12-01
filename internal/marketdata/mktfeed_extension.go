//go:build extension

package mktdata

import (
	extensionmktfeed "github.com/murphytalk/urphin/extension/mktfeed"
	"github.com/murphytalk/urphin/extension/mktfeed/options"
	c "github.com/murphytalk/urphin/internal"
)

func regExtendedMktFeedFactories(factories MktFeedFactoryMap) {
	extensionmktfeed.RegExtendedMktFeedFactories(factories)
}

type extraService struct {
	options.MarketData
	extraFeeds *extensionmktfeed.ExtraFeeds
}

func newExtraService() extraService {
	feeds := extensionmktfeed.NewExtraFeeds()
	return extraService{MarketData: feeds.Service, extraFeeds: feeds}
}

func (m *Service) startExtraMktFeed(config MktDataConfig) {
	m.mu.RLock()
	running := make(map[c.QuoteSource]MktDataFeed, len(m.feeds))
	for source, provider := range m.feeds {
		provider.mu.Lock()
		if provider.started {
			running[source] = provider.feed
		}
		provider.mu.Unlock()
	}
	m.mu.RUnlock()
	m.extraFeeds.StartExtraMktFeed(m.ctx, config, running, m.factories, m.yahooAPI, m.chanError)
}

func (s extraService) closeSubscriptions() { s.extraFeeds.CloseSubscriptions() }

func (s extraService) close() error { return s.extraFeeds.Stop() }
