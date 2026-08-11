//go:build windows

package acsm

import (
	"fmt"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const fileMapRead = 0x0004

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procOpenFileMapping = kernel32.NewProc("OpenFileMappingW")
	procMapViewOfFile   = kernel32.NewProc("MapViewOfFile")
	procUnmapViewOfFile = kernel32.NewProc("UnmapViewOfFile")
)

type mapping struct {
	handle syscall.Handle
	base   unsafe.Pointer
}

// openMapping opens the first of names that exists and maps size bytes of it.
// The pages AC creates are larger than the prefixes this package declares, so a
// short view is expected.
func openMapping(names []string, size uintptr) (*mapping, error) {
	var lastErr error
	for _, name := range names {
		wide, err := syscall.UTF16PtrFromString(name)
		if err != nil {
			return nil, err
		}
		h, _, errno := procOpenFileMapping.Call(fileMapRead, 0, uintptr(unsafe.Pointer(wide)))
		if h == 0 {
			lastErr = fmt.Errorf("OpenFileMapping(%s): %w", name, errno)
			continue
		}
		addr, _, errno := procMapViewOfFile.Call(h, fileMapRead, 0, 0, size)
		if addr == 0 {
			syscall.CloseHandle(syscall.Handle(h))
			lastErr = fmt.Errorf("MapViewOfFile(%s): %w", name, errno)
			continue
		}
		// MapViewOfFile hands back the mapped address as a uintptr, so this
		// conversion is the only way to reach the memory. `go vet` reports
		// "possible misuse of unsafe.Pointer" here and cannot be told
		// otherwise; the address is a live mapping that stays valid until
		// UnmapViewOfFile, which is exactly what the check cannot prove.
		// (`go test` does not run this analyzer, so tests stay clean.)
		return &mapping{handle: syscall.Handle(h), base: unsafe.Pointer(addr)}, nil
	}
	return nil, lastErr
}

func (m *mapping) close() {
	if m == nil {
		return
	}
	procUnmapViewOfFile.Call(uintptr(m.base))
	syscall.CloseHandle(m.handle)
}

// A Reader holds open views of the three shared memory pages.
type Reader struct {
	phys, gfx, stat *mapping
	static          Static
}

// Open attaches to the running game. It fails if Assetto Corsa is not running,
// since the pages exist only for the lifetime of the process that created them.
func Open() (*Reader, error) {
	r := &Reader{}
	var err error
	if r.phys, err = openMapping(physicsNames, unsafe.Sizeof(Physics{})); err != nil {
		return nil, fmt.Errorf("acsm: %w (is Assetto Corsa running?)", err)
	}
	if r.gfx, err = openMapping(graphicsNames, unsafe.Sizeof(Graphics{})); err != nil {
		r.Close()
		return nil, fmt.Errorf("acsm: %w", err)
	}
	if r.stat, err = openMapping(staticNames, unsafe.Sizeof(Static{})); err != nil {
		r.Close()
		return nil, fmt.Errorf("acsm: %w", err)
	}
	r.static = *(*Static)(r.stat.base)
	return r, nil
}

// Static returns the session metadata, captured when Open ran.
func (r *Reader) Static() Static { return r.static }

// Refresh re-reads the static page, which the game rewrites when a new session
// starts.
func (r *Reader) Refresh() { r.static = *(*Static)(r.stat.base) }

// Read copies a matched pair of physics and graphics samples.
//
// The game writes these pages while we read them, so a naive copy can splice
// two different ticks together — the front half of one and the back half of the
// next. Each page opens with a packetId that the game bumps per update, so the
// copy is bracketed by two loads of it and retried when they disagree.
func (r *Reader) Read() (Physics, Graphics, error) {
	for attempt := 0; attempt < 16; attempt++ {
		pBefore := atomic.LoadInt32((*int32)(r.phys.base))
		gBefore := atomic.LoadInt32((*int32)(r.gfx.base))

		p := *(*Physics)(r.phys.base)
		g := *(*Graphics)(r.gfx.base)

		if atomic.LoadInt32((*int32)(r.phys.base)) == pBefore &&
			atomic.LoadInt32((*int32)(r.gfx.base)) == gBefore {
			return p, g, nil
		}
	}
	return Physics{}, Graphics{}, fmt.Errorf("acsm: pages kept changing mid-read")
}

// Close releases the views.
func (r *Reader) Close() error {
	r.phys.close()
	r.gfx.close()
	r.stat.close()
	r.phys, r.gfx, r.stat = nil, nil, nil
	return nil
}
