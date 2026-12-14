package labels

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/drpcorg/nodecore/pkg/utils"
	"github.com/rs/zerolog/log"
	"github.com/samber/lo"
)

type LabelsProcessor interface {
	utils.Lifecycle
	Subscribe(name string) *utils.Subscription[lo.Tuple2[string, string]]
	// DetectOnce runs every detector once and returns the labels they found. It starts
	// nothing and publishes nothing.
	DetectOnce(ctx context.Context) []lo.Tuple2[string, string]
}

type GenericLabelsProcessor struct {
	upstreamId string
	delay      time.Duration

	lifecycle  *utils.GenericLifecycle
	subManager *utils.SubscriptionManager[lo.Tuple2[string, string]]

	labelsDetectors []LabelsDetector
}

func (b *GenericLabelsProcessor) Start() {
	b.lifecycle.Start(func(ctx context.Context) (func(), error) {
		labelDetectorsChanArr := make([]<-chan lo.Tuple2[string, string], 0, len(b.labelsDetectors))
		for _, detector := range b.labelsDetectors {
			labelDetectorsChanArr = append(labelDetectorsChanArr, b.detectLabels(ctx, detector))
		}
		labelsChan := lo.FanIn(100, labelDetectorsChanArr...)

		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case labels, ok := <-labelsChan:
					if ok {
						log.Info().Msgf("upstream '%s' label of %s is %s", b.upstreamId, labels.A, labels.B)
						b.subManager.Publish(labels)
					}
				}
			}
		}()
		return nil, nil
	})
}

func (b *GenericLabelsProcessor) Stop() {
	log.Info().Msgf("stopping labels processor of upstream '%s'", b.upstreamId)
	b.lifecycle.Stop()
}

func (b *GenericLabelsProcessor) Running() bool {
	return b.lifecycle.Running()
}

func (b *GenericLabelsProcessor) Subscribe(name string) *utils.Subscription[lo.Tuple2[string, string]] {
	return b.subManager.Subscribe(name)
}

// DetectOnce runs the detectors concurrently and waits for all of them. What a detector
// answers when its probe fails is the detector's own business: most answer nothing, some
// answer the label their failure maps to. A cancelled context gives no labels at all, since
// such a detector would otherwise report the cancellation as a label.
func (b *GenericLabelsProcessor) DetectOnce(ctx context.Context) []lo.Tuple2[string, string] {
	var (
		detections sync.WaitGroup
		mu         sync.Mutex
		detected   []lo.Tuple2[string, string]
	)
	for _, detector := range b.labelsDetectors {
		detections.Go(func() {
			found := detector.DetectLabels(ctx)

			mu.Lock()
			defer mu.Unlock()
			for key, value := range found {
				if key == "" || value == "" {
					continue
				}
				detected = append(detected, lo.T2(key, value))
			}
		})
	}
	detections.Wait()

	if ctx.Err() != nil {
		return nil
	}
	return detected
}

// Reset tells the detectors that remember something about the node to forget it. The
// processor itself keeps nothing between runs.
func (b *GenericLabelsProcessor) Reset() {
	for _, detector := range b.labelsDetectors {
		if resetter, ok := detector.(utils.Resetter); ok {
			resetter.Reset()
		}
	}
}

func NewGenericLabelsProcessor(
	ctx context.Context,
	upstreamId string,
	labelsDetectors []LabelsDetector,
	delay time.Duration,
) *GenericLabelsProcessor {
	if len(labelsDetectors) == 0 {
		return nil
	}

	name := fmt.Sprintf("%s_labels_processor", upstreamId)
	return &GenericLabelsProcessor{
		upstreamId:      upstreamId,
		subManager:      utils.NewSubscriptionManager[lo.Tuple2[string, string]](name),
		lifecycle:       utils.NewGenericLifecycle(name, ctx),
		labelsDetectors: labelsDetectors,
		delay:           delay,
	}
}

func (b *GenericLabelsProcessor) detectLabels(ctx context.Context, detector LabelsDetector) chan lo.Tuple2[string, string] {
	labelsChan := make(chan lo.Tuple2[string, string], 10)

	go func() {
		defer close(labelsChan)
		detectLabelsAndSend(ctx, detector, labelsChan)

		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(b.delay):
				detectLabelsAndSend(ctx, detector, labelsChan)
			}
		}
	}()

	return labelsChan
}

func detectLabelsAndSend(ctx context.Context, detector LabelsDetector, labelsChan chan lo.Tuple2[string, string]) {
	labels := detector.DetectLabels(ctx)
	if ctx.Err() != nil {
		// a cancelled probe has no verdict: a detector that maps a failed request to a
		// label would otherwise report the cancellation as one
		return
	}
	for key, value := range labels {
		if key == "" || value == "" {
			continue
		}
		labelsChan <- lo.T2(key, value)
	}
}

var _ LabelsProcessor = (*GenericLabelsProcessor)(nil)
var _ utils.Resetter = (*GenericLabelsProcessor)(nil)
