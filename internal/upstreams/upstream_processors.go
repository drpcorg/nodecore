package upstreams

import (
	"context"

	"github.com/drpcorg/nodecore/internal/config"
	"github.com/drpcorg/nodecore/internal/upstreams/blocks"
	"github.com/drpcorg/nodecore/internal/upstreams/caps"
	"github.com/drpcorg/nodecore/internal/upstreams/chains_specific"
	"github.com/drpcorg/nodecore/internal/upstreams/compatible_clients"
	"github.com/drpcorg/nodecore/internal/upstreams/connectors"
	"github.com/drpcorg/nodecore/internal/upstreams/event_processors"
	"github.com/drpcorg/nodecore/internal/upstreams/lower_bounds"
	"github.com/drpcorg/nodecore/internal/upstreams/methods"
	"github.com/drpcorg/nodecore/pkg/chains"
	specs "github.com/drpcorg/public/pkg/methods"
	"github.com/samber/lo"
)

func CreateHeadProcessor(
	ctx context.Context,
	conf *config.Upstream,
	headConnector connectors.ApiConnector,
	chainSpecific chains_specific.ChainSpecific,
) blocks.HeadProcessor {
	return blocks.NewGenericHeadProcessor(ctx, conf, headConnector, chainSpecific, chainSpecific.ChainValidator())
}

func CreateHeadEventProcessor(
	ctx context.Context,
	conf *config.Upstream,
	chain chains.Chain,
	headProcessor blocks.HeadProcessor,
) event_processors.UpstreamStateEventProcessor {
	eventProcessor := event_processors.NewHeadEventProcessor(ctx, conf.Id, chain, headProcessor)
	if eventProcessor == nil {
		return nil
	}
	return eventProcessor
}

func CreateHealthEventProcessor(
	ctx context.Context,
	conf *config.Upstream,
	chainSpecific chains_specific.ChainSpecific,
) event_processors.UpstreamStateEventProcessor {
	validator := createHealthValidationProcessor(chainSpecific, conf.Options)
	if validator == nil {
		return nil
	}
	eventProcessor := event_processors.NewGenericHealthEventProcessor(ctx, conf.Id, conf.Options, validator)
	if eventProcessor == nil {
		return nil
	}
	return eventProcessor
}

func CreateSettingsEventProcessor(
	ctx context.Context,
	conf *config.Upstream,
	configuredChain *chains.ConfiguredChain,
	chainSpecific chains_specific.ChainSpecific,
	compatibleClients *compatible_clients.Registry,
) event_processors.UpstreamStateEventProcessor {
	validator := createSettingValidationProcessor(chainSpecific, conf, configuredChain, compatibleClients)
	if validator == nil {
		return nil
	}
	eventProcessor := event_processors.NewGenericSettingsEventProcessor(ctx, conf.Id, conf.Options, validator)
	if eventProcessor == nil {
		return nil
	}
	return eventProcessor
}

func CreateLowerBoundsEventProcessor(
	ctx context.Context,
	conf *config.Upstream,
	chainSpecific chains_specific.ChainSpecific,
	headProcessor blocks.HeadProcessor,
) event_processors.UpstreamStateEventProcessor {
	var head lower_bounds.HeadSource
	if headProcessor != nil {
		head = headProcessor
	}
	lowerBoundProcessor := createLowerBoundsProcessor(ctx, chainSpecific, conf, head)
	if lowerBoundProcessor == nil {
		return nil
	}
	eventProcessor := event_processors.NewGenericLowerBoundEventProcessor(ctx, conf.Id, lowerBoundProcessor)
	if eventProcessor == nil {
		return nil
	}
	return eventProcessor
}

func CreateBlockEventProcessor(
	ctx context.Context,
	conf *config.Upstream,
	chainSpecific chains_specific.ChainSpecific,
	configuredChain *chains.ConfiguredChain,
) event_processors.UpstreamStateEventProcessor {
	blockProcessor := createBlockProcessor(chainSpecific)
	if blockProcessor == nil {
		return nil
	}
	eventProcessor := event_processors.NewGenericBlockEventProcessor(ctx, conf.Id, configuredChain.Chain, blockProcessor)
	if eventProcessor == nil {
		return nil
	}
	return eventProcessor
}

func CreateCapEventProcessor(
	ctx context.Context,
	conf *config.Upstream,
	chainSpecific chains_specific.ChainSpecific,
	connectorsInfo *connectorsInfo,
	upstreamMethods methods.Methods,
	headProcessor blocks.HeadProcessor,
) event_processors.UpstreamStateEventProcessor {
	wsConnector, _ := lo.Find(connectorsInfo.allConnectors, func(c connectors.ApiConnector) bool {
		return c.GetType() == specs.WebsocketConnector
	})
	input := caps.DetectorInput{
		WsConnector:   wsConnector,
		HeadConnector: connectorsInfo.headConnector,
		Methods:       upstreamMethods,
		Head:          headProcessor,
	}

	capProcessor := caps.NewGenericCapProcessor(ctx, conf.Id, chainSpecific.CapDetectors(input))
	if capProcessor == nil {
		return nil
	}
	eventProcessor := event_processors.NewGenericCapEventProcessor(ctx, conf.Id, capProcessor)
	if eventProcessor == nil {
		return nil
	}
	return eventProcessor
}

func CreateMethodsEventProcessor(
	ctx context.Context,
	conf *config.Upstream,
	chainSpecific chains_specific.ChainSpecific,
) event_processors.UpstreamStateEventProcessor {
	methodsProcessor := createMethodsProcessor(chainSpecific, conf.Options)
	if methodsProcessor == nil {
		return nil
	}
	eventProcessor := event_processors.NewMethodsEventProcessor(ctx, conf.Id, methodsProcessor)
	if eventProcessor == nil {
		return nil
	}
	return eventProcessor
}

func CreateLabelsEventProcessor(
	ctx context.Context,
	conf *config.Upstream,
	chainSpecific chains_specific.ChainSpecific,
) event_processors.UpstreamStateEventProcessor {
	labelsProcessor := createLabelsProcessor(chainSpecific, conf.Options)
	if labelsProcessor == nil {
		return nil
	}
	eventProcessor := event_processors.NewLabelsEventProcessor(ctx, conf.Id, labelsProcessor)
	if eventProcessor == nil {
		return nil
	}
	return eventProcessor
}
