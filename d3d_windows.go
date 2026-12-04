package main

import (
	_ "embed"
	"errors"
	"fmt"
	"sort"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

//go:embed rays.hlsl
var rayShader []byte

type d3dObject struct {
	vtable *[128]uintptr
}

//go:uintptrescapes
func (o *d3dObject) call(slot int, args ...uintptr) uintptr {
	call := make([]uintptr, 1, len(args)+1)
	call[0] = uintptr(unsafe.Pointer(o))
	call = append(call, args...)
	result, _, _ := syscall.SyscallN(o.vtable[slot], call...)
	return result
}

func (o *d3dObject) release() {
	if o != nil {
		o.call(2)
	}
}

func d3dError(operation string, result uintptr) error {
	if int32(result) < 0 {
		return fmt.Errorf("%s: HRESULT 0x%08X", operation, uint32(result))
	}
	return nil
}

type bufferDescription struct {
	Bytes, Usage, Bind, CPU, Misc, Stride uint32
}
type viewDescription struct {
	Format, Dimension, First, Count, Flags uint32
}
type mappedBuffer struct {
	Data       unsafe.Pointer
	Row, Depth uint32
}
type float4 [4]float32
type gpuObject struct {
	Center, Extent, Color, Optics, Transfer float4
	Rotation, Clip                          float4
}
type gpuScene struct {
	Frame                   [4]uint32
	Eye, Right, Up, Forward float4
	Counts                  [4]uint32
	LightIndices            [64]uint32
	PortalIndices           [64]uint32
	Objects                 [68]gpuObject
}

type d3dRenderer struct {
	device, context, shader, constants *d3dObject
	output, readback, view             *d3dObject
	pixelCount                         int
}

func compileRayShader() (*d3dObject, error) {
	code, first := compileRayShaderWithFlags(1 << 15) // D3DCOMPILE_OPTIMIZATION_LEVEL3
	if first == nil {
		return code, nil
	}
	code, second := compileRayShaderWithFlags(1 << 2) // D3DCOMPILE_SKIP_OPTIMIZATION
	if second == nil {
		return code, nil
	}
	return nil, errors.Join(first, second)
}

func compileRayShaderWithFlags(flags uintptr) (*d3dObject, error) {
	compile := windows.NewLazySystemDLL("d3dcompiler_47.dll").NewProc("D3DCompile")
	if err := compile.Find(); err != nil {
		return nil, err
	}
	entry := []byte("main\x00")
	target := []byte("cs_5_0\x00")
	var code, diagnostics *d3dObject
	result, _, _ := compile.Call(uintptr(unsafe.Pointer(&rayShader[0])), uintptr(len(rayShader)),
		0, 0, 0, uintptr(unsafe.Pointer(&entry[0])), uintptr(unsafe.Pointer(&target[0])),
		flags, 0, uintptr(unsafe.Pointer(&code)), uintptr(unsafe.Pointer(&diagnostics)))
	defer diagnostics.release()
	if err := d3dError("D3DCompile", result); err != nil {
		code.release()
		if diagnostics != nil {
			// GetBufferPointer returns a pointer to memory owned by the blob.
			address := diagnostics.call(3)
			data := *(*unsafe.Pointer)(unsafe.Pointer(&address))
			size := int(diagnostics.call(4))
			return nil, fmt.Errorf("%w: %s", err, unsafe.Slice((*byte)(data), size))
		}
		return nil, err
	}
	if code == nil {
		return nil, errors.New("D3DCompile returned no shader")
	}
	return code, nil
}

type adapterDescription struct {
	Name                                    [128]uint16
	Vendor, Device, Subsystem, Revision     uint32
	VideoMemory, SystemMemory, SharedMemory uintptr
	LUIDLow                                 uint32
	LUIDHigh                                int32
	Flags                                   uint32
}

type selectedAdapter struct {
	handle *d3dObject
	desc   adapterDescription
}

func hardwareAdapters() []selectedAdapter {
	createFactory := windows.NewLazySystemDLL("dxgi.dll").NewProc("CreateDXGIFactory1")
	if createFactory.Find() != nil {
		return nil
	}
	id := windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba,
		Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	var factory *d3dObject
	result, _, _ := createFactory.Call(uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&factory)))
	if int32(result) < 0 || factory == nil {
		return nil
	}
	defer factory.release()
	var adapters []selectedAdapter
	for index := uintptr(0); index < 16; index++ {
		var handle *d3dObject
		// IDXGIFactory1::EnumAdapters1 and IDXGIAdapter1::GetDesc1.
		if int32(factory.call(12, index, uintptr(unsafe.Pointer(&handle)))) < 0 || handle == nil {
			break
		}
		var desc adapterDescription
		if int32(handle.call(10, uintptr(unsafe.Pointer(&desc)))) < 0 || desc.Flags&2 != 0 {
			handle.release()
			continue
		}
		adapters = append(adapters, selectedAdapter{handle, desc})
	}
	sort.SliceStable(adapters, func(i, j int) bool {
		return adapters[i].desc.VideoMemory > adapters[j].desc.VideoMemory
	})
	return adapters
}

func createD3DDevice(adapter *d3dObject, driver uintptr) (*d3dRenderer, error) {
	r := new(d3dRenderer)
	create := windows.NewLazySystemDLL("d3d11.dll").NewProc("D3D11CreateDevice")
	if err := create.Find(); err != nil {
		return nil, err
	}
	const sdkVersion = 7
	featureLevels := [...]uint32{0xb100, 0xb000}
	result, _, _ := create.Call(uintptr(unsafe.Pointer(adapter)), driver, 0, 0,
		uintptr(unsafe.Pointer(&featureLevels[0])), uintptr(len(featureLevels)),
		sdkVersion, uintptr(unsafe.Pointer(&r.device)), 0, uintptr(unsafe.Pointer(&r.context)))
	if err := d3dError("D3D11CreateDevice", result); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func newD3DRenderer() (*d3dRenderer, error) {
	adapters := hardwareAdapters()
	defer func() {
		for _, adapter := range adapters {
			adapter.handle.release()
		}
	}()
	var r *d3dRenderer
	var failures []error
	for _, adapter := range adapters {
		var err error
		r, err = createD3DDevice(adapter.handle, 0) // D3D_DRIVER_TYPE_UNKNOWN with explicit adapter
		if err == nil {
			break
		}
		failures = append(failures, fmt.Errorf("%s: %w", windows.UTF16ToString(adapter.desc.Name[:]), err))
	}
	if r == nil {
		var err error
		r, err = createD3DDevice(nil, 1) // Default hardware adapter
		if err != nil {
			return nil, errors.Join(append(failures, err)...)
		}
	}
	return initializeD3DRenderer(r)
}

func initializeD3DRenderer(r *d3dRenderer) (*d3dRenderer, error) {
	code, err := compileRayShader()
	if err != nil {
		r.close()
		return nil, err
	}
	defer code.release()
	// ID3D11Device::CreateComputeShader
	if err := d3dError("CreateComputeShader", r.device.call(18, code.call(3), code.call(4), 0,
		uintptr(unsafe.Pointer(&r.shader)))); err != nil {
		r.close()
		return nil, err
	}
	desc := bufferDescription{Bytes: uint32(unsafe.Sizeof(gpuScene{})), Bind: 4}
	if err := r.createBuffer(desc, &r.constants); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func (r *d3dRenderer) createBuffer(desc bufferDescription, target **d3dObject) error {
	// ID3D11Device::CreateBuffer
	return d3dError("CreateBuffer", r.device.call(3, uintptr(unsafe.Pointer(&desc)), 0,
		uintptr(unsafe.Pointer(target))))
}

func (r *d3dRenderer) clearFrameBuffers() {
	r.view.release()
	r.output.release()
	r.readback.release()
	r.view, r.output, r.readback = nil, nil, nil
	r.pixelCount = 0
}

func (r *d3dRenderer) close() {
	r.clearFrameBuffers()
	r.constants.release()
	r.shader.release()
	r.context.release()
	r.device.release()
}

func (r *d3dRenderer) allocate(pixels int) error {
	if r.pixelCount == pixels {
		return nil
	}
	r.clearFrameBuffers()
	size := uint32(pixels * 4)
	if err := r.createBuffer(bufferDescription{Bytes: size, Bind: 0x80}, &r.output); err != nil {
		return err
	}
	if err := r.createBuffer(bufferDescription{Bytes: size, Usage: 3, CPU: 0x20000}, &r.readback); err != nil {
		return err
	}
	// DXGI_FORMAT_R32_UINT, D3D11_UAV_DIMENSION_BUFFER.
	view := viewDescription{Format: 42, Dimension: 1, Count: uint32(pixels)}
	if err := d3dError("CreateUnorderedAccessView", r.device.call(8, uintptr(unsafe.Pointer(r.output)),
		uintptr(unsafe.Pointer(&view)), uintptr(unsafe.Pointer(&r.view)))); err != nil {
		return err
	}
	r.pixelCount = pixels
	return nil
}

func vector4(v vector, w float32) float4 {
	return float4{float32(v[0]), float32(v[1]), float32(v[2]), w}
}

func packScene(s *renderScene) gpuScene {
	data := gpuScene{
		Frame: [4]uint32{uint32(s.Width), uint32(s.Height), uint32(len(s.Objects)), uint32(s.Selected + 1)},
		Eye:   vector4(s.Position, 0), Right: vector4(s.Right, 0),
		Up: vector4(s.Up, 0), Forward: vector4(s.Forward, float32(min(s.bounceLimit(), 128))),
	}
	if s.Panorama {
		data.Right[3] = 1
	}
	for i, o := range s.Objects {
		if o.Shape < 2 && o.Glow > 0 {
			data.LightIndices[data.Counts[0]] = uint32(i)
			data.Counts[0]++
		}
		if o.Shape >= 2 {
			data.PortalIndices[data.Counts[1]] = uint32(i)
			data.Counts[1]++
		}
		var player float32
		if o.Player {
			player = 1
		}
		data.Objects[i] = gpuObject{
			Center:   vector4(o.Position, float32(o.Shape)),
			Rotation: float4{float32(o.Rotation[0]), float32(o.Rotation[1]), float32(o.Rotation[2]), float32(o.Rotation[3])},
			Extent:   vector4(o.Extent, float32(o.Partner)),
			Color:    vector4(o.Color, float32(o.Glow)),
			Optics:   float4{float32(o.Reflection), float32(o.Glass), float32(o.Dispersion), player},
			Transfer: float4{float32(o.Alternate), float32(o.rayAccuracy()), float32(o.Pick), float32(o.refractiveIndex())},
			Clip:     float4{float32(o.Clip[0]), float32(o.Clip[1]), float32(o.Clip[2]), float32(o.Clip[3])},
		}
	}
	return data
}

func (r *d3dRenderer) draw(s *renderScene) ([]byte, error) {
	pixels := s.Width * s.Height
	if err := r.allocate(pixels); err != nil {
		return nil, err
	}
	data := packScene(s)
	ctx := r.context
	const (
		updateSubresource       = 48
		setShader               = 69
		setConstantBuffers      = 71
		setUnorderedAccessViews = 68
		dispatch                = 41
		copyResource            = 47
		mapResource             = 14
		unmapResource           = 15
	)
	ctx.call(updateSubresource, uintptr(unsafe.Pointer(r.constants)), 0, 0, uintptr(unsafe.Pointer(&data)), 0, 0)
	ctx.call(setShader, uintptr(unsafe.Pointer(r.shader)), 0, 0)
	ctx.call(setConstantBuffers, 0, 1, uintptr(unsafe.Pointer(&r.constants)))
	ctx.call(setUnorderedAccessViews, 0, 1, uintptr(unsafe.Pointer(&r.view)), 0)
	ctx.call(dispatch, uintptr((s.Width+7)/8), uintptr((s.Height+3)/4), 1)
	var noView *d3dObject
	ctx.call(setUnorderedAccessViews, 0, 1, uintptr(unsafe.Pointer(&noView)), 0)
	ctx.call(copyResource, uintptr(unsafe.Pointer(r.readback)), uintptr(unsafe.Pointer(r.output)))
	var mapped mappedBuffer
	if err := d3dError("Map", ctx.call(mapResource, uintptr(unsafe.Pointer(r.readback)), 0, 1, 0,
		uintptr(unsafe.Pointer(&mapped)))); err != nil {
		return nil, err
	}
	defer ctx.call(unmapResource, uintptr(unsafe.Pointer(r.readback)), 0)
	frame := make([]byte, pixels*5)
	rgba := unsafe.Slice((*uint32)(unsafe.Pointer(&frame[0])), pixels)
	ids := frame[pixels*4:]
	for i, pixel := range unsafe.Slice((*uint32)(mapped.Data), pixels) {
		rgba[i] = pixel | 0xff000000
		ids[i] = byte(pixel >> 24)
	}
	return frame, nil
}

// The HTTP frame slot serializes access to the D3D immediate context.
func makeDesktopRenderer() func(*renderScene) ([]byte, string, error) {
	var once sync.Once
	var gpu *d3dRenderer
	var gpuFailure error
	return func(scene *renderScene) ([]byte, string, error) {
		once.Do(func() { gpu, gpuFailure = newD3DRenderer() })
		if gpu != nil {
			frame, err := gpu.draw(scene)
			if err == nil {
				return frame, "D3D11", nil
			}
			gpuFailure = err
			gpu.close()
			gpu = nil
		}
		if scene.Width > 1280 || scene.Height > 900 || scene.Width*scene.Height > 900000 {
			return nil, "CPU", gpuFailure
		}
		return renderFrame(scene), "CPU", gpuFailure
	}
}
