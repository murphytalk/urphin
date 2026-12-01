//go:build !extension

package mktdata

func regExtendedMktFeedFactories(factories MktFeedFactoryMap) {
}

type extraService struct{}

func newExtraService() extraService { return extraService{} }

func (*Service) startExtraMktFeed(MktDataConfig) {}

func (extraService) closeSubscriptions() {}

func (extraService) close() error { return nil }
