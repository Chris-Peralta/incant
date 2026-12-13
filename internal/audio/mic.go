package audio

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"

	"github.com/gen2brain/malgo"

	"github.com/Chris-Peralta/incant/internal/wav"
)

// Mic captures an input device, by default the system's, through
// miniaudio, which converts whatever the device delivers to 16 kHz mono
// 16-bit. Device names the one to use, empty for the default.
type Mic struct {
	Device string
	Logger *log.Logger
	mu     sync.Mutex
	cur    *capture
}

// capture is one Start's context and device, freed once.
type capture struct {
	ctx  *malgo.AllocatedContext
	dev  *malgo.Device
	once sync.Once
}

func (c *capture) free() {
	c.once.Do(func() {
		if c.dev != nil {
			c.dev.Uninit()
		}
		_ = c.ctx.Uninit()
		c.ctx.Free()
	})
}

func (m *Mic) Chosen() string { return m.Device }

// Choose uses the device name from the next Start on, the default when
// empty.
func (m *Mic) Choose(name string) { m.Device = name }

func (m *Mic) context() (*malgo.AllocatedContext, error) {
	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, func(msg string) {
		if m.Logger != nil {
			m.Logger.Print("miniaudio: " + strings.TrimSpace(msg))
		}
	})
	if err != nil {
		return nil, fmt.Errorf("audio context: %w", err)
	}
	return ctx, nil
}

// Device is an input device: its name, which identifies it, and whether
// it is the system's default.
type Device struct {
	Name    string
	Default bool
}

// Devices are the input devices.
func (m *Mic) Devices() ([]Device, error) {
	ctx, err := m.context()
	if err != nil {
		return nil, err
	}
	defer func() { _ = ctx.Uninit(); ctx.Free() }()
	infos, err := ctx.Devices(malgo.Capture)
	if err != nil {
		return nil, err
	}
	out := make([]Device, len(infos))
	for i, d := range infos {
		out[i] = Device{Name: d.Name(), Default: d.IsDefault != 0}
	}
	return out, nil
}

func (m *Mic) Start(ctx context.Context) (<-chan []float32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	actx, err := m.context()
	if err != nil {
		return nil, err
	}
	c := &capture{ctx: actx}
	cfg := malgo.DefaultDeviceConfig(malgo.Capture)
	if m.Device != "" {
		infos, err := actx.Devices(malgo.Capture)
		if err != nil {
			c.free()
			return nil, fmt.Errorf("capture devices: %w", err)
		}
		i := slices.IndexFunc(infos, func(d malgo.DeviceInfo) bool { return d.Name() == m.Device })
		if i < 0 {
			c.free()
			return nil, fmt.Errorf("no capture device %q", m.Device)
		}
		cfg.Capture.DeviceID = infos[i].ID.Pointer()
	}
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
	c.dev, err = malgo.InitDevice(actx.Context, cfg, cb)
	if err != nil {
		c.free()
		return nil, fmt.Errorf("capture device: %w", err)
	}
	if err := c.dev.Start(); err != nil {
		c.free()
		return nil, fmt.Errorf("start capture: %w", err)
	}
	if m.Logger != nil {
		m.Logger.Printf("audio: capturing at %d Hz (device runs at %d Hz)", c.dev.SampleRate(), c.dev.CaptureInternalSampleRate())
	}
	m.cur = c
	go func() {
		<-ctx.Done()
		c.free()
		close(ch)
	}()
	return ch, nil
}

// Close releases the device; the channel Start returned closes once its
// context ends.
func (m *Mic) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cur != nil {
		m.cur.free()
	}
	return nil
}
