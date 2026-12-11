package event_processors

import (
	"context"
	"fmt"

	"github.com/drpcorg/nodecore/internal/protocol"
	"github.com/drpcorg/nodecore/internal/upstreams/labels"
	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/rs/zerolog/log"
)

type LabelsEventProcessor struct {
	lifecycle       *utils.GenericLifecycle
	upstreamId      string
	emitter         Emitter
	labelsProcessor labels.LabelsProcessor
}

func (l *LabelsEventProcessor) Start() {
	l.lifecycle.Start(func(ctx context.Context) (func(), error) {
		l.labelsProcessor.Start()

		labelsSub := l.labelsProcessor.Subscribe(fmt.Sprintf("%s_labels", l.upstreamId))

		go func() {
			defer labelsSub.Unsubscribe()
			for {
				select {
				case <-ctx.Done():
					log.Info().Msgf("stopping labels events of upstream '%s'", l.upstreamId)
					return
				case upstreamLabels, ok := <-labelsSub.Events:
					if ok {
						l.emitter(&protocol.LabelsUpstreamStateEvent{Labels: upstreamLabels})
					}
				}
			}
		}()

		return l.labelsProcessor.Stop, nil
	})
}

func (l *LabelsEventProcessor) Stop() {
	l.lifecycle.Stop()
}

func (l *LabelsEventProcessor) Running() bool {
	return l.lifecycle.Running()
}

// Reset makes the labels processor's detectors forget what they remember about the node.
func (l *LabelsEventProcessor) Reset() {
	if resetter, ok := l.labelsProcessor.(utils.Resetter); ok {
		resetter.Reset()
	}
}

// CheckOnce detects the labels once and returns one event per label.
func (l *LabelsEventProcessor) CheckOnce(ctx context.Context) []protocol.AbstractUpstreamStateEvent {
	detected := l.labelsProcessor.DetectOnce(ctx)

	events := make([]protocol.AbstractUpstreamStateEvent, 0, len(detected))
	for _, label := range detected {
		events = append(events, &protocol.LabelsUpstreamStateEvent{Labels: label})
	}
	return events
}

func (l *LabelsEventProcessor) SetEmitter(emitter Emitter) {
	l.emitter = emitter
}

func (l *LabelsEventProcessor) Type() EventProcessorType {
	return LabelsProcessorType
}

func NewLabelsEventProcessor(
	ctx context.Context,
	upstreamId string,
	labelsProcessor labels.LabelsProcessor,
) *LabelsEventProcessor {
	if labelsProcessor == nil {
		return nil
	}

	return &LabelsEventProcessor{
		lifecycle:       utils.NewGenericLifecycle(fmt.Sprintf("%s_labels_event_processor", upstreamId), ctx),
		upstreamId:      upstreamId,
		labelsProcessor: labelsProcessor,
	}
}

var _ UpstreamStateEventProcessor = (*LabelsEventProcessor)(nil)
var _ AdmissionCheck = (*LabelsEventProcessor)(nil)
var _ utils.Resetter = (*LabelsEventProcessor)(nil)
