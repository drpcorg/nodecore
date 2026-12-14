package event_processors

import (
	"context"
	"fmt"
	"time"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/validations"
	"github.com/drpcorg/nodecore/pkg/chains"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/rs/zerolog/log"
)

type ValidationEventProcessor[R any] interface {
	UpstreamStateEventProcessor

	Validate(ctx context.Context) R
}

type SettingsEventProcessor interface {
	ValidationEventProcessor[validations.ValidationSettingResult]
}

type GenericSettingsEventProcessor struct {
	lifecycle          *utils.GenericLifecycle
	upstreamId         string
	validationInterval time.Duration
	validator          *validations.ValidationProcessor[validations.ValidationSettingResult]
	emitter            Emitter
}

func (b *GenericSettingsEventProcessor) Type() EventProcessorType {
	return SettingsValidatorProcessorType
}

func (b *GenericSettingsEventProcessor) SetEmitter(emitter Emitter) {
	b.emitter = emitter
}

func (b *GenericSettingsEventProcessor) Start() {
	b.lifecycle.Start(func(ctx context.Context) (func(), error) {
		go func() {
			for {
				select {
				case <-ctx.Done():
					log.Info().Msgf("stopping settings validations events of upstream '%s'", b.upstreamId)
					return
				case <-time.After(b.validationInterval):
					// The verdict is reported every tick. The upstream's state reducer owns the
					// valid/invalid state and ignores repeats, which is what lets a Valid tick
					// re-admit an upstream that something else (the head guard) removed.
					result := b.Validate(ctx)
					if ctx.Err() != nil {
						// a cancelled probe has no verdict; the next select sees ctx.Done()
						continue
					}
					switch result {
					case validations.FatalSettingError:
						b.emitter(&protocol.FatalErrorUpstreamStateEvent{})
					case validations.SettingsError:
						log.Debug().Msg("keep validating...")
					case validations.Valid:
						b.emitter(&protocol.ValidUpstreamStateEvent{})
					case validations.UnknownResult:
						// skip
					}
				}
			}
		}()
		return nil, nil
	})
}

func (b *GenericSettingsEventProcessor) Stop() {
	b.lifecycle.Stop()
}

func (b *GenericSettingsEventProcessor) Running() bool {
	return b.lifecycle.Running()
}

func (b *GenericSettingsEventProcessor) Validate(ctx context.Context) validations.ValidationSettingResult {
	return b.validator.Validate(ctx)
}

func NewGenericSettingsEventProcessor(
	ctx context.Context,
	upstreamId string,
	options *chains.Options,
	validator *validations.ValidationProcessor[validations.ValidationSettingResult],
) *GenericSettingsEventProcessor {
	if validator == nil || (*options.DisableValidation || *options.DisableSettingsValidation) {
		return nil
	}

	return &GenericSettingsEventProcessor{
		lifecycle:          utils.NewGenericLifecycle(fmt.Sprintf("%s_settings_event_processor", upstreamId), ctx),
		validationInterval: options.ValidationInterval,
		validator:          validator,
		upstreamId:         upstreamId,
	}
}

type HealthEventProcessor interface {
	ValidationEventProcessor[protocol.AvailabilityStatus]
}

type GenericHealthEventProcessor struct {
	lifecycle          *utils.GenericLifecycle
	emitter            Emitter
	upstreamId         string
	validationInterval time.Duration
	validator          *validations.ValidationProcessor[protocol.AvailabilityStatus]
}

func (b *GenericHealthEventProcessor) Type() EventProcessorType {
	return HealthValidatorProcessorType
}

func (b *GenericHealthEventProcessor) SetEmitter(emitter Emitter) {
	b.emitter = emitter
}

func (b *GenericHealthEventProcessor) Start() {
	b.lifecycle.Start(func(ctx context.Context) (func(), error) {
		go func() {
			b.validateHealth(ctx)
			for {
				select {
				case <-ctx.Done():
					log.Info().Msgf("stopping health validations events of upstream '%s'", b.upstreamId)
					return
				case <-time.After(b.validationInterval):
					b.validateHealth(ctx)
				}
			}
		}()

		return nil, nil
	})
}

func (b *GenericHealthEventProcessor) Stop() {
	b.lifecycle.Stop()
}

func (b *GenericHealthEventProcessor) Running() bool {
	return b.lifecycle.Running()
}

func (b *GenericHealthEventProcessor) Validate(ctx context.Context) protocol.AvailabilityStatus {
	return b.validator.Validate(ctx)
}

// CheckOnce validates once and returns the verdict as a status event, or nothing when the
// context was cancelled: a cancelled probe reads as Unavailable, which is not a verdict
// about the node.
func (b *GenericHealthEventProcessor) CheckOnce(ctx context.Context) []protocol.AbstractUpstreamStateEvent {
	availabilityStatus := b.Validate(ctx)
	if ctx.Err() != nil {
		return nil
	}
	log.Debug().Msgf("availability status of upstream '%s' - %s", b.upstreamId, availabilityStatus)

	return []protocol.AbstractUpstreamStateEvent{&protocol.StatusUpstreamStateEvent{Status: availabilityStatus}}
}

func (b *GenericHealthEventProcessor) validateHealth(ctx context.Context) {
	for _, event := range b.CheckOnce(ctx) {
		b.emitter(event)
	}
}

func NewGenericHealthEventProcessor(
	ctx context.Context,
	upstreamId string,
	options *chains.Options,
	validator *validations.ValidationProcessor[protocol.AvailabilityStatus],
) *GenericHealthEventProcessor {
	if validator == nil || (*options.DisableValidation || *options.DisableHealthValidation) {
		return nil
	}

	return &GenericHealthEventProcessor{
		lifecycle:          utils.NewGenericLifecycle(fmt.Sprintf("%s_health_event_processor", upstreamId), ctx),
		validationInterval: options.ValidationInterval,
		validator:          validator,
		upstreamId:         upstreamId,
	}
}

var _ HealthEventProcessor = (*GenericHealthEventProcessor)(nil)
var _ AdmissionCheck = (*GenericHealthEventProcessor)(nil)
var _ SettingsEventProcessor = (*GenericSettingsEventProcessor)(nil)
