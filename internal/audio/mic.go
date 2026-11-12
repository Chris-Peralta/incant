package audio

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/gen2brain/malgo"

	"voxmacs/helper/internal/wav"
)

// Mic captures the default input device through miniaudio, which converts
// whatever the device delivers to 16 kHz mono 16-bit.
type Mic struct {
	ctx    *malgo.AllocatedContext
	dev    *malgo.Device
	Logger *log.Logger
}

func (m *Mic) Start(ctx context.Context) (<-chan []float32, error) {
	var err error
	m.ctx, err = malgo.InitContext(nil, malgo.ContextConfig{}, func(msg string) {
		if m.Logger != nil {
			m.Logger.Print("miniaudio: " + strings.TrimSpace(msg))
		}
	})
	if err != nil {
		return nil, fmt.Errorf("audio context: %w", err)
	}
	cfg := malgo.DefaultDeviceConfig(malgo.Capture)
	cfg.Capture.Format = malgo.FormatS16
	cfg.Capture.Channels = 1
	cfg.SampleRate = Rate
	cfg.PeriodSizeInMilliseconds = 20
	// Ten seconds of 20 ms chunks: the first switch to a large vocabulary
	// (mixed mode) builds its graph for over a second, and speech then
	// must wait, not be dropped.
	ch := make(chan []float32, 500)
	cb := malgo.DeviceCallbacks{
		Data: func(_, in []byte, _ uint32) {
			select {
			case ch <- wav.FromPCM16(in):
			default:
				if m.Logger != nil {
					m.Logger.Print("audio: consumer too slow, dropped a chunk")
				}
			}
		},
	}
	m.dev, err = malgo.InitDevice(m.ctx.Context, cfg, cb)
	if err != nil {
		m.ctx.Free()
		return nil, fmt.Errorf("capture device: %w", err)
	}
	if err := m.dev.Start(); err != nil {
		m.dev.Uninit()
		m.ctx.Free()
		return nil, fmt.Errorf("start capture: %w", err)
	}
	if m.Logger != nil {
		m.Logger.Printf("audio: capturing at %d Hz (device runs at %d Hz)", m.dev.SampleRate(), m.dev.CaptureInternalSampleRate())
	}
	go func() {
		<-ctx.Done()
		m.Close()
		close(ch)
	}()
	return ch, nil
}

func (m *Mic) Close() error {
	if m.dev != nil {
		m.dev.Uninit()
		m.dev = nil
	}
	if m.ctx != nil {
		_ = m.ctx.Uninit()
		m.ctx.Free()
		m.ctx = nil
	}
	return nil
}
