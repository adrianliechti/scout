package rtc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/adrianliechti/scout/browser"
	"github.com/adrianliechti/scout/internal/codec"
	"golang.org/x/sys/windows"
)

var (
	mfplat = windows.NewLazySystemDLL("mfplat.dll")
	mf     = windows.NewLazySystemDLL("mf.dll")
	mfrw   = windows.NewLazySystemDLL("mfreadwrite.dll")
	ole    = windows.NewLazySystemDLL("ole32.dll")

	mfStartup          = mfplat.NewProc("MFStartup")
	mfCreateAttributes = mfplat.NewProc("MFCreateAttributes")
	mfCreateMediaType  = mfplat.NewProc("MFCreateMediaType")
	mfCreateSample     = mfplat.NewProc("MFCreateSample")
	mfCreateBuffer     = mfplat.NewProc("MFCreateMemoryBuffer")
	mfEnumDevices      = mf.NewProc("MFEnumDeviceSources")
	mfCreateReader     = mfrw.NewProc("MFCreateSourceReaderFromMediaSource")
	coInitialize       = ole.NewProc("CoInitializeEx")
	coUninitialize     = ole.NewProc("CoUninitialize")
	coCreateInstance   = ole.NewProc("CoCreateInstance")

	friendlyName  = captureGUID("60d0e559-52f8-4fa2-bbce-acdb34a8ec01")
	audioEndpoint = captureGUID("30da9258-feb9-47a7-a453-763a7a8e1c5f")
	videoLink     = captureGUID("58f0aad8-22bf-4f8a-bb3d-d2c4978c6e2f")
	mmEnumerator  = captureGUID("bcde0395-e52f-467c-8e3d-c4579291692e")
	immEnumerator = captureGUID("a95664d2-9614-4f35-a746-de8db63617e6")
	sourceType    = captureGUID("c60ac5fe-252a-478f-a0ef-bc8fa5f7cad3")
	audioDevice   = captureGUID("14dd9a1c-7cff-41be-b1b9-ba1ac6ecb571")
	videoDevice   = captureGUID("8ac3587a-4ae7-42d8-99e0-0a6013eef90f")
	mediaSource   = captureGUID("279a808d-aec7-40c8-9c6b-a6b492c78a66")
	processVideo  = captureGUID("0f81da2c-b537-4672-a8b2-a681b17307a3")

	majorType     = captureGUID("48eba18e-f8c9-4687-bf11-0a74c9f96a8f")
	subType       = captureGUID("f7e34c9a-42e8-4714-b74b-cb29d72c35e5")
	frameSize     = captureGUID("1652c33d-d6b2-4012-b834-72030849a37d")
	frameRate     = captureGUID("c459a2e8-3d2c-4e44-b132-fee5156c7bb0")
	interlaceMode = captureGUID("e2724bb8-e676-4806-b4b2-a8d6efb44ccd")
	bitRate       = captureGUID("20332624-fb0d-4d9e-bd0d-cbf6786c102e")
	h264Profile   = captureGUID("ad76a80b-2d5c-4e0b-b375-64e520137036")
	h264Level     = captureGUID("96f66574-11c5-4015-8666-bff516436da7")
	sequence      = captureGUID("3c036de7-3ad0-4c9e-9216-ee6d6ac21cb3")
	audioRate     = captureGUID("5faeeae7-0290-4c31-9e8a-c534f68d9dba")
	audioChannels = captureGUID("37e48bf5-645e-4c5b-89de-ada9e29b696a")
	audioBits     = captureGUID("f2deb57f-40fa-4764-aa33-ed4f2d1ff669")
	audioAlign    = captureGUID("322de230-9eeb-43bd-ab7a-ff412251541d")
	audioBytes    = captureGUID("1aab75c8-cfef-451c-ab95-ac034b8e1731")
	aacPayload    = captureGUID("bfbabe79-7434-4d1c-94f0-72a3b9e17188")
	aacProfile    = captureGUID("7632f0e6-9538-4d61-acda-ea29c8c14456")
	aacType       = captureGUID("00001610-0000-0010-8000-00aa00389b71")
	aacEncoder    = captureGUID("93af0c51-2275-45d2-a35b-f2ba21caed00")
	audioType     = captureGUID("73647561-0000-0010-8000-00aa00389b71")
	videoType     = captureGUID("73646976-0000-0010-8000-00aa00389b71")
	pcmType       = captureGUID("00000001-0000-0010-8000-00aa00389b71")
	nv12Type      = captureGUID("3231564e-0000-0010-8000-00aa00389b71")
	h264Type      = captureGUID("34363248-0000-0010-8000-00aa00389b71")
	h264Encoder   = captureGUID("6ca50344-051a-4ded-9779-a43305165e35")
	transform     = captureGUID("bf94c121-5b05-4e6f-8000-ba598961414d")
)

const (
	attrGetUINT64          = 8
	attrGetAllocatedString = 13
	attrGetBlob            = 15
	attrSetUINT32          = 21
	attrSetUINT64          = 22
	attrSetGUID            = 24

	activateObject = 33
	sourceShutdown = 12

	readerCurrentType   = 6
	readerSetType       = 7
	readerRead          = 9
	readerAudio         = 0xfffffffd
	readerVideo         = 0xfffffffc
	readerEndOfStream   = 2
	readerFormatChanged = 0x20

	sampleTime       = 35
	sampleDuration   = 37
	sampleContiguous = 41
	sampleAddBuffer  = 42
	bufferLock       = 3
	bufferUnlock     = 4

	mftOutputInfo      = 7
	mftSetInput        = 15
	mftSetOutput       = 16
	mftCurrentOutput   = 18
	mftMessage         = 23
	mftInput           = 24
	mftOutput          = 25
	mftProvidesSamples = 0x100
	mftNeedMoreInput   = 0xc00d6d72
	mftBeginStreaming  = 0x10000000
	mftStartStream     = 0x10000003
)

type captureCOM struct{ vtable *[64]uintptr }

//go:uintptrescapes
func (p *captureCOM) call(slot int, args ...uintptr) uint32 {
	params := append([]uintptr{uintptr(unsafe.Pointer(p))}, args...)
	result, _, _ := syscall.SyscallN(p.vtable[slot], params...)
	runtime.KeepAlive(p)
	return uint32(result)
}

func (p *captureCOM) release() {
	if p != nil {
		p.call(2)
	}
}

func captureGUID(s string) windows.GUID {
	id, err := windows.GUIDFromString("{" + s + "}")
	if err != nil {
		panic(err)
	}
	return id
}

func captureHR(name string, result uint32) error {
	if int32(result) < 0 {
		return fmt.Errorf("%s: HRESULT %#08x", name, result)
	}
	return nil
}

//go:uintptrescapes
func captureObject(proc *windows.LazyProc, args ...uintptr) (*captureCOM, error) {
	if err := proc.Find(); err != nil {
		return nil, err
	}
	var object *captureCOM
	result, _, _ := proc.Call(append(args, uintptr(unsafe.Pointer(&object)))...)
	if err := captureHR(proc.Name, uint32(result)); err != nil {
		return nil, err
	}
	if object == nil {
		return nil, fmt.Errorf("%s returned no object", proc.Name)
	}
	return object, nil
}

func attrGUID(p *captureCOM, key, val windows.GUID) error {
	return captureHR("SetGUID", p.call(attrSetGUID, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&val))))
}

func attrU32(p *captureCOM, key windows.GUID, val uint32) error {
	return captureHR("SetUINT32", p.call(attrSetUINT32, uintptr(unsafe.Pointer(&key)), uintptr(val)))
}

func attrPair(p *captureCOM, key windows.GUID, numerator, denominator uint32) error {
	val := uint64(numerator)<<32 | uint64(denominator)
	return captureHR("SetUINT64", p.call(attrSetUINT64, uintptr(unsafe.Pointer(&key)), uintptr(val)))
}

func attrGetPair(p *captureCOM, key windows.GUID) (uint32, uint32) {
	var val uint64
	p.call(attrGetUINT64, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&val)))
	return uint32(val >> 32), uint32(val)
}

func captureAvailable() bool { return mfEnumDevices.Find() == nil }

var startMediaFoundation = sync.OnceValue(func() error {
	if err := mfStartup.Find(); err != nil {
		return err
	}
	result, _, _ := mfStartup.Call(0x00020070, 0)
	return captureHR("MFStartup", uint32(result))
})

func withMediaFoundation(run func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	result, _, _ := coInitialize.Call(0, 0)
	if err := captureHR("CoInitializeEx", uint32(result)); err != nil {
		return err
	}
	defer coUninitialize.Call()
	if err := startMediaFoundation(); err != nil {
		return err
	}
	return run()
}

func captureNative(ctx context.Context, kind, id string, sink browser.CaptureSink) error {
	return withMediaFoundation(func() error {
		return captureWindows(ctx, kind == "video", id, sink)
	})
}

func captureWindows(ctx context.Context, video bool, id string, sink browser.CaptureSink) error {
	source, err := openWindowsCapture(video, id)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		result, _, _ := coInitialize.Call(0, 0)
		if int32(result) >= 0 {
			defer coUninitialize.Call()
			source.call(sourceShutdown)
		}
	})
	defer func() {
		if stop() {
			source.call(sourceShutdown)
		} else {
			<-done
		}
		source.release()
	}()

	attributes, err := captureObject(mfCreateAttributes, 1)
	if err != nil {
		return err
	}
	defer attributes.release()
	if video {
		if err := attrU32(attributes, processVideo, 1); err != nil {
			return err
		}
	}
	reader, err := captureObject(mfCreateReader, uintptr(unsafe.Pointer(source)), uintptr(unsafe.Pointer(attributes)))
	if err != nil {
		return err
	}
	defer reader.release()
	if video {
		return captureWindowsVideo(ctx, reader, sink.Frame)
	}
	return captureWindowsAudio(ctx, reader, sink)
}

func inputString(device *captureCOM, key windows.GUID) string {
	var p *uint16
	var length uint32
	result := device.call(attrGetAllocatedString, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&length)))
	if int32(result) < 0 || p == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16ToString(unsafe.Slice(p, length))
}

func inputID(device *captureCOM, video bool) string {
	if video {
		return inputString(device, videoLink)
	}
	return inputString(device, audioEndpoint)
}

// IMMDeviceEnumerator's default capture endpoint uses the same identifier
// as MF_DEVSOURCE_ATTRIBUTE_SOURCE_TYPE_AUDCAP_ENDPOINT_ID.
func preferredMicrophone() string {
	enumerator, err := captureObject(coCreateInstance, uintptr(unsafe.Pointer(&mmEnumerator)), 0, 1, uintptr(unsafe.Pointer(&immEnumerator)))
	if err != nil {
		return ""
	}
	defer enumerator.release()
	var endpoint *captureCOM
	// GetDefaultAudioEndpoint(eCapture, eMultimedia)
	if int32(enumerator.call(4, 1, 1, uintptr(unsafe.Pointer(&endpoint)))) < 0 || endpoint == nil {
		return ""
	}
	defer endpoint.release()
	var id *uint16
	if int32(endpoint.call(5, uintptr(unsafe.Pointer(&id)))) < 0 || id == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(id))
	return windows.UTF16PtrToString(id)
}

func captureDevices(video bool) ([]browser.CaptureDevice, error) {
	var list []browser.CaptureDevice
	err := withMediaFoundation(func() error {
		return windowsDevices(video, func(devices []*captureCOM) error {
			var preferred string
			if !video {
				preferred = preferredMicrophone()
			}
			for _, device := range devices {
				id := inputID(device, video)
				if id == "" {
					continue
				}
				list = append(list, browser.CaptureDevice{ID: id, Label: inputString(device, friendlyName)})
				if id == preferred {
					list[0], list[len(list)-1] = list[len(list)-1], list[0]
				}
			}
			return nil
		})
	})
	return list, err
}

func openWindowsCapture(video bool, id string) (*captureCOM, error) {
	var source *captureCOM
	err := windowsDevices(video, func(devices []*captureCOM) error {
		err := errors.New("requested media capture device is unavailable")
		for _, device := range devices {
			if id != "" && inputID(device, video) != id {
				continue
			}
			err = captureHR("ActivateObject", device.call(activateObject, uintptr(unsafe.Pointer(&mediaSource)), uintptr(unsafe.Pointer(&source))))
			if err == nil {
				return nil
			}
		}
		return err
	})
	return source, err
}

func windowsDevices(video bool, visit func([]*captureCOM) error) error {
	attributes, err := captureObject(mfCreateAttributes, 1)
	if err != nil {
		return err
	}
	defer attributes.release()
	device := audioDevice
	if video {
		device = videoDevice
	}
	if err := attrGUID(attributes, sourceType, device); err != nil {
		return err
	}
	var list **captureCOM
	var count uint32
	result, _, _ := mfEnumDevices.Call(uintptr(unsafe.Pointer(attributes)), uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&count)))
	if err := captureHR("MFEnumDeviceSources", uint32(result)); err != nil {
		return err
	}
	if list != nil {
		defer windows.CoTaskMemFree(unsafe.Pointer(list))
	}
	if count == 0 || list == nil {
		return visit(nil)
	}
	devices := unsafe.Slice(list, count)
	defer func() {
		for _, device := range devices {
			device.release()
		}
	}()
	return visit(devices)
}

func readWindowsSample(reader *captureCOM, stream uintptr) (*captureCOM, int64, error) {
	var sample *captureCOM
	var timestamp int64
	var flags uint32
	result := reader.call(readerRead, stream, 0, 0, uintptr(unsafe.Pointer(&flags)), uintptr(unsafe.Pointer(&timestamp)), uintptr(unsafe.Pointer(&sample)))
	if err := captureHR("ReadSample", result); err != nil {
		return nil, 0, err
	}
	if flags&(readerEndOfStream|readerFormatChanged) != 0 {
		sample.release()
		return nil, 0, errors.New("Windows capture stream stopped or changed format")
	}
	return sample, timestamp, nil
}

func captureSampleBytes(sample *captureCOM) ([]byte, error) {
	var buffer *captureCOM
	if err := captureHR("ConvertToContiguousBuffer", sample.call(sampleContiguous, uintptr(unsafe.Pointer(&buffer)))); err != nil {
		return nil, err
	}
	defer buffer.release()
	var ptr *byte
	var size uint32
	if err := captureHR("IMFMediaBuffer.Lock", buffer.call(bufferLock, uintptr(unsafe.Pointer(&ptr)), 0, uintptr(unsafe.Pointer(&size)))); err != nil {
		return nil, err
	}
	defer buffer.call(bufferUnlock)
	if ptr == nil || size > 32<<20 {
		return nil, errors.New("invalid Windows capture buffer")
	}
	return bytes.Clone(unsafe.Slice(ptr, size)), nil
}

func captureWindowsAudio(ctx context.Context, reader *captureCOM, sink browser.CaptureSink) error {
	emit := sink.Frame
	format, err := captureObject(mfCreateMediaType)
	if err != nil {
		return err
	}
	defer format.release()
	if err = errors.Join(attrGUID(format, majorType, audioType), attrGUID(format, subType, pcmType),
		attrU32(format, audioRate, 48000), attrU32(format, audioChannels, 1), attrU32(format, audioBits, 16),
		attrU32(format, audioAlign, 2), attrU32(format, audioBytes, 96000)); err != nil {
		return err
	}
	if err = captureHR("SetCurrentMediaType", reader.call(readerSetType, readerAudio, 0, uintptr(unsafe.Pointer(format)))); err != nil {
		return err
	}
	output, err := captureObject(mfCreateMediaType)
	if err != nil {
		return err
	}
	defer output.release()
	if err = errors.Join(attrGUID(output, majorType, audioType), attrGUID(output, subType, aacType),
		attrU32(output, audioRate, 48000), attrU32(output, audioChannels, 1), attrU32(output, audioBits, 16),
		attrU32(output, audioBytes, 12000), attrU32(output, aacPayload, 0), attrU32(output, aacProfile, 0x29)); err != nil {
		return err
	}
	encoder, err := openWindowsEncoder(aacEncoder, format, output, false)
	if err != nil {
		return err
	}
	defer encoder.release()

	var info struct{ flags, size, align uint32 }
	if err = captureHR("GetOutputStreamInfo", encoder.call(mftOutputInfo, 0, uintptr(unsafe.Pointer(&info)))); err != nil {
		return err
	}
	track := browser.MediaTrack{Kind: "audio", Format: "mp4a", Codec: "mp4a.40.2", ConfigBox: "esds",
		Config: codec.ESDescriptor([]byte{0x11, 0x88}), SampleRate: 48000, Timescale: 48000, Channels: 1}
	var telephony pcmuCapture
	var pts int64
	for ctx.Err() == nil {
		sample, _, err := readWindowsSample(reader, readerAudio)
		if err != nil {
			return err
		}
		if sample == nil {
			continue
		}
		pcm, err := captureSampleBytes(sample)
		if err != nil {
			sample.release()
			return err
		}
		if sink.PCM != nil {
			sink.PCM(pcm)
		}
		telephony.push(pcm, emit)
		result := encoder.call(mftInput, 0, uintptr(unsafe.Pointer(sample)), 0)
		sample.release()
		if err := captureHR("IMFTransform.ProcessInput", result); err != nil {
			return err
		}
		for {
			sample, err := windowsEncodedSample(encoder, info.flags, info.size)
			if err != nil {
				return err
			}
			if sample == nil {
				break
			}
			data, err := captureSampleBytes(sample)
			sample.release()
			if err != nil {
				return err
			}
			emit(track, browser.MediaSample{Data: data, PTS: pts, DTS: pts, Duration: 1024, Sync: true})
			pts += 1024
		}
	}
	return ctx.Err()
}

// The AAC stream drives local preview. The same PCM input also supplies
// 20 ms G.711 packets when a WebRTC peer offers PCMU.
type pcmuCapture struct {
	sum    int
	input  int
	output int
	pts    int64
	packet [160]byte
}

func (c *pcmuCapture) push(pcm []byte, emit func(browser.MediaTrack, browser.MediaSample)) {
	track := browser.MediaTrack{Kind: "audio", Codec: "pcmu", SampleRate: 8000, Timescale: 8000, Channels: 1}
	for len(pcm) >= 2 {
		c.sum += int(int16(binary.LittleEndian.Uint16(pcm)))
		c.input++
		pcm = pcm[2:]
		if c.input != 6 {
			continue
		}
		sample := c.sum / c.input
		c.sum, c.input = 0, 0
		var sign byte
		if sample < 0 {
			sample, sign = -sample, 0x80
		}
		value := min(sample, 32635) + 132
		exponent := bits.Len(uint(value)) - 8
		c.packet[c.output] = ^(sign | byte(exponent<<4) | byte(value>>(exponent+3))&15)
		c.output++
		if c.output == len(c.packet) {
			emit(track, browser.MediaSample{Data: bytes.Clone(c.packet[:]), PTS: c.pts, DTS: c.pts, Duration: 160, Sync: true})
			c.pts += 160
			c.output = 0
		}
	}
}

func captureWindowsVideo(ctx context.Context, reader *captureCOM, emit func(browser.MediaTrack, browser.MediaSample)) error {
	input, err := captureObject(mfCreateMediaType)
	if err != nil {
		return err
	}
	defer input.release()
	const width, height, fps = 640, 480, 30
	if err = errors.Join(attrGUID(input, majorType, videoType), attrGUID(input, subType, nv12Type),
		attrPair(input, frameSize, width, height), attrPair(input, frameRate, fps, 1), attrU32(input, interlaceMode, 2)); err != nil {
		return err
	}
	if err = captureHR("SetCurrentMediaType", reader.call(readerSetType, readerVideo, 0, uintptr(unsafe.Pointer(input)))); err != nil {
		return err
	}
	var current *captureCOM
	if err = captureHR("GetCurrentMediaType", reader.call(readerCurrentType, readerVideo, uintptr(unsafe.Pointer(&current)))); err != nil {
		return err
	}
	defer current.release()
	encoder, err := configureWindowsVideoEncoder(current)
	if err != nil {
		return err
	}
	defer encoder.release()

	var info struct{ flags, size, align uint32 }
	if err = captureHR("GetOutputStreamInfo", encoder.call(mftOutputInfo, 0, uintptr(unsafe.Pointer(&info)))); err != nil {
		return err
	}
	var h264 avcFrames
	track := browser.MediaTrack{Kind: "video", Format: "avc1", Codec: "avc1", ConfigBox: "avcC", Timescale: 90000}
	streamHeaders := windowsAVCHeaders(encoder)
	h264.frame(streamHeaders, &track)
	var origin int64
	var started bool
	for ctx.Err() == nil {
		sample, _, err := readWindowsSample(reader, readerVideo)
		if err != nil {
			return err
		}
		if sample == nil {
			continue
		}
		result := encoder.call(mftInput, 0, uintptr(unsafe.Pointer(sample)), 0)
		sample.release()
		if err := captureHR("IMFTransform.ProcessInput", result); err != nil {
			return err
		}
		for {
			sample, err := windowsEncodedSample(encoder, info.flags, info.size)
			if err != nil {
				return err
			}
			if sample == nil {
				break
			}
			var time, duration int64
			sample.call(sampleTime, uintptr(unsafe.Pointer(&time)))
			sample.call(sampleDuration, uintptr(unsafe.Pointer(&duration)))
			data, err := captureSampleBytes(sample)
			sample.release()
			if err != nil {
				return err
			}
			if len(track.Config) == 0 && len(streamHeaders) == 0 {
				streamHeaders = windowsAVCHeaders(encoder)
				h264.frame(streamHeaders, &track)
			}
			data, sync := h264.frame(data, &track)
			if len(track.Config) == 0 || !started && !sync || len(data) == 0 {
				continue
			}
			if !started {
				started, origin = true, time
			}
			pts := (time - origin) * 9 / 1000
			ticks := duration * 9 / 1000
			if ticks <= 0 {
				ticks = 90000 / fps
			}
			emit(track, browser.MediaSample{Data: data, PTS: pts, DTS: pts, Duration: uint32(ticks), Sync: sync})
		}
	}
	return ctx.Err()
}

func configureWindowsVideoEncoder(input *captureCOM) (*captureCOM, error) {
	w, h := attrGetPair(input, frameSize)
	fps, scale := attrGetPair(input, frameRate)
	output, err := captureObject(mfCreateMediaType)
	if err != nil {
		return nil, err
	}
	defer output.release()
	if err = errors.Join(attrGUID(output, majorType, videoType), attrGUID(output, subType, h264Type),
		attrPair(output, frameSize, w, h), attrPair(output, frameRate, fps, scale),
		attrU32(output, interlaceMode, 2), attrU32(output, bitRate, 1000000),
		attrU32(output, h264Profile, 66), attrU32(output, h264Level, 31)); err != nil {
		return nil, err
	}
	return openWindowsEncoder(h264Encoder, input, output, true)
}

func openWindowsEncoder(class windows.GUID, input, output *captureCOM, outputFirst bool) (*captureCOM, error) {
	encoder, err := captureObject(coCreateInstance, uintptr(unsafe.Pointer(&class)), 0, 1, uintptr(unsafe.Pointer(&transform)))
	if err != nil {
		return nil, err
	}
	type step struct {
		name   string
		result func() uint32
	}
	first := step{"IMFTransform.SetInputType", func() uint32 { return encoder.call(mftSetInput, 0, uintptr(unsafe.Pointer(input)), 0) }}
	second := step{"IMFTransform.SetOutputType", func() uint32 { return encoder.call(mftSetOutput, 0, uintptr(unsafe.Pointer(output)), 0) }}
	if outputFirst {
		first, second = second, first
	}
	for _, call := range []step{
		first, second,
		{"MFT_MESSAGE_NOTIFY_BEGIN_STREAMING", func() uint32 { return encoder.call(mftMessage, mftBeginStreaming, 0) }},
		{"MFT_MESSAGE_NOTIFY_START_OF_STREAM", func() uint32 { return encoder.call(mftMessage, mftStartStream, 0) }},
	} {
		if err := captureHR(call.name, call.result()); err != nil {
			encoder.release()
			return nil, err
		}
	}
	return encoder, nil
}

func windowsAVCHeaders(encoder *captureCOM) []byte {
	var format *captureCOM
	if int32(encoder.call(mftCurrentOutput, 0, uintptr(unsafe.Pointer(&format)))) < 0 || format == nil {
		return nil
	}
	defer format.release()
	data := make([]byte, 1024)
	var count uint32
	result := format.call(attrGetBlob, uintptr(unsafe.Pointer(&sequence)), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), uintptr(unsafe.Pointer(&count)))
	if int32(result) < 0 || count > uint32(len(data)) {
		return nil
	}
	return data[:count]
}

func windowsEncodedSample(encoder *captureCOM, flags, size uint32) (*captureCOM, error) {
	var output struct {
		stream uint32
		sample *captureCOM
		status uint32
		events *captureCOM
	}
	if flags&mftProvidesSamples == 0 {
		sample, err := captureObject(mfCreateSample)
		if err != nil {
			return nil, err
		}
		buffer, err := captureObject(mfCreateBuffer, uintptr(max(size, 1<<20)))
		if err != nil {
			sample.release()
			return nil, err
		}
		result := sample.call(sampleAddBuffer, uintptr(unsafe.Pointer(buffer)))
		buffer.release()
		if err := captureHR("AddBuffer", result); err != nil {
			sample.release()
			return nil, err
		}
		output.sample = sample
	}
	var status uint32
	result := encoder.call(mftOutput, 0, 1, uintptr(unsafe.Pointer(&output)), uintptr(unsafe.Pointer(&status)))
	output.events.release()
	if result == mftNeedMoreInput {
		output.sample.release()
		return nil, nil
	}
	if err := captureHR("IMFTransform.ProcessOutput", result); err != nil {
		output.sample.release()
		return nil, err
	}
	return output.sample, nil
}
