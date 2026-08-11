// Package acsm reads live telemetry from Assetto Corsa's shared memory.
//
// AC publishes three named shared-memory pages while it runs — acpmf_physics,
// acpmf_graphics and acpmf_static — and overwrites them in place. Nothing is
// persisted by the game, so a time series only exists if something polls and
// records it.
//
// # Struct layouts
//
// The page layouts are C structs from the AC SDK. Kunos appended fields across
// versions, so any offset that is wrong yields plausible-looking numbers rather
// than an error. Two things guard against that:
//
// First, the structs here are deliberately truncated. Only the prefix up to the
// last field this package needs is declared, because every field after it is a
// chance to be wrong for no benefit. Everything read from acpmf_physics lives in
// its first 56 bytes, which is the most stable part of the layout.
//
// Second, Problems reports values that are outside physical range. Run
// `aclog -verify` against a live session before trusting a capture; a bad offset
// shows up there immediately.
//
// Reading is Windows-only. The rest of the package builds everywhere so the
// analysis side can be developed on Linux.
package acsm

import (
	"fmt"
	"strconv"
	"unicode/utf16"
)

// Session status, the value of Graphics.Status. Physics is stale outside
// StatusLive.
const (
	StatusOff    int32 = 0
	StatusReplay int32 = 1
	StatusLive   int32 = 2
	StatusPause  int32 = 3
)

// Shared memory page names. AC creates them in the session-local namespace;
// some builds are reachable without the prefix, so both are tried.
var (
	physicsNames  = []string{`Local\acpmf_physics`, `acpmf_physics`}
	graphicsNames = []string{`Local\acpmf_graphics`, `acpmf_graphics`}
	staticNames   = []string{`Local\acpmf_static`, `acpmf_static`}
)

// Physics is the prefix of SPageFilePhysics through accG, updated at the
// physics tick.
type Physics struct {
	PacketID   int32
	Gas        float32 // 0..1
	Brake      float32 // 0..1
	Fuel       float32
	Gear       int32 // 0=reverse, 1=neutral, 2=first
	RPMs       int32
	SteerAngle float32
	SpeedKmh   float32
	Velocity   [3]float32
	AccG       [3]float32 // [0] lateral, [1] vertical, [2] longitudinal
}

// Graphics is the prefix of SPageFileGraphics through carCoordinates, updated
// roughly per rendered frame.
type Graphics struct {
	PacketID    int32
	Status      int32
	Session     int32
	CurrentTime [15]uint16
	LastTime    [15]uint16
	BestTime    [15]uint16
	Split       [15]uint16

	CompletedLaps        int32
	Position             int32
	ICurrentTime         int32 // ms into the current lap
	ILastTime            int32
	IBestTime            int32
	SessionTimeLeft      float32
	DistanceTraveled     float32
	IsInPit              int32
	CurrentSectorIndex   int32
	LastSectorTime       int32
	NumberOfLaps         int32
	TyreCompound         [33]uint16
	ReplayTimeMultiplier float32

	NormalizedCarPosition float32 // 0..1 around the lap
	CarCoordinates        [3]float32
}

// Static is the prefix of SPageFileStatic through trackConfiguration, written
// once when a session starts.
type Static struct {
	SMVersion        [15]uint16
	ACVersion        [15]uint16
	NumberOfSessions int32
	NumCars          int32
	CarModel         [33]uint16
	Track            [33]uint16
	PlayerName       [33]uint16
	PlayerSurname    [33]uint16
	PlayerNick       [33]uint16

	SectorCount         int32
	MaxTorque           float32
	MaxPower            float32
	MaxRPM              int32
	MaxFuel             float32
	SuspensionMaxTravel [4]float32
	TyreRadius          [4]float32
	MaxTurboBoost       float32
	Deprecated1         float32
	Deprecated2         float32

	PenaltiesEnabled         int32
	AidFuelRate              float32
	AidTireRate              float32
	AidMechanicalDamage      float32
	AidAllowTyreBlankets     int32
	AidStability             float32
	AidAutoClutch            int32
	AidAutoBlip              int32
	HasDRS                   int32
	HasERS                   int32
	HasKERS                  int32
	KersMaxJ                 float32
	EngineBrakeSettingsCount int32
	ErsPowerControllerCount  int32

	// TrackSPlineLength is the lap distance in metres. It is what converts
	// Graphics.NormalizedCarPosition into real distance.
	TrackSPlineLength  float32
	TrackConfiguration [33]uint16
}

func (s *Static) CarModelName() string     { return wstr(s.CarModel[:]) }
func (s *Static) TrackName() string        { return wstr(s.Track[:]) }
func (s *Static) LayoutName() string       { return wstr(s.TrackConfiguration[:]) }
func (s *Static) DriverName() string       { return wstr(s.PlayerName[:]) }
func (s *Static) SharedMemVersion() string { return wstr(s.SMVersion[:]) }

// wstr decodes a fixed-size UTF-16 field, stopping at the first NUL.
func wstr(u []uint16) string {
	for i, c := range u {
		if c == 0 {
			u = u[:i]
			break
		}
	}
	return string(utf16.Decode(u))
}

// A Sample is one logged row: the schema this package exists to produce.
type Sample struct {
	LapID     int32   // completed lap count at the time of the sample
	Timestamp int32   // ms into the current lap, from the sim clock
	Distance  float32 // metres travelled around the lap
	X, Y, Z   float32 // world position
	Speed     float32 // km/h
	Throttle  float32 // 0..1
	Brake     float32 // 0..1
	Steering  float32
	Gear      int32 // -1 reverse, 0 neutral, 1..n forward
	RPM       int32
	LatG      float32
	LongG     float32
}

// Columns names the CSV header, in the order Record writes them.
var Columns = []string{
	"lap_id", "timestamp", "track_distance", "x", "y", "z",
	"speed", "throttle", "brake", "steering", "gear", "rpm", "lat_g", "long_g",
}

// NewSample builds a row from a matched pair of page reads. trackLength scales
// the normalized position into metres.
func NewSample(p *Physics, g *Graphics, trackLength float32) Sample {
	return Sample{
		LapID:     g.CompletedLaps,
		Timestamp: g.ICurrentTime,
		Distance:  g.NormalizedCarPosition * trackLength,
		X:         g.CarCoordinates[0],
		Y:         g.CarCoordinates[1],
		Z:         g.CarCoordinates[2],
		Speed:     p.SpeedKmh,
		Throttle:  p.Gas,
		Brake:     p.Brake,
		Steering:  p.SteerAngle,
		Gear:      p.Gear - 1, // sim reports 0=reverse, 1=neutral
		RPM:       p.RPMs,
		LatG:      p.AccG[0],
		LongG:     p.AccG[2],
	}
}

// Record renders the sample as CSV fields.
func (s Sample) Record() []string {
	f := func(v float32) string { return strconv.FormatFloat(float64(v), 'f', 4, 32) }
	return []string{
		strconv.Itoa(int(s.LapID)),
		strconv.Itoa(int(s.Timestamp)),
		f(s.Distance), f(s.X), f(s.Y), f(s.Z),
		f(s.Speed), f(s.Throttle), f(s.Brake), f(s.Steering),
		strconv.Itoa(int(s.Gear)),
		strconv.Itoa(int(s.RPM)),
		f(s.LatG), f(s.LongG),
	}
}

// Problems reports values outside physical range. A populated list during a
// live session means a struct offset is wrong, not that the driving was
// unusual — the checks are deliberately loose enough that real driving, however
// bad, stays inside them.
func Problems(p *Physics, g *Graphics, s *Static) []string {
	var out []string
	bad := func(cond bool, format string, args ...any) {
		if cond {
			out = append(out, fmt.Sprintf(format, args...))
		}
	}

	bad(p.Gas < -0.01 || p.Gas > 1.01, "gas %.3f outside 0..1", p.Gas)
	bad(p.Brake < -0.01 || p.Brake > 1.01, "brake %.3f outside 0..1", p.Brake)
	bad(p.SpeedKmh < -1 || p.SpeedKmh > 500, "speed %.1f km/h implausible", p.SpeedKmh)
	bad(p.RPMs < 0 || p.RPMs > 25000, "rpm %d implausible", p.RPMs)
	bad(p.Gear < 0 || p.Gear > 10, "raw gear %d outside 0..10", p.Gear)
	for i, a := range p.AccG {
		bad(a < -10 || a > 10, "accG[%d] = %.2f g implausible", i, a)
	}

	bad(g.NormalizedCarPosition < -0.01 || g.NormalizedCarPosition > 1.01,
		"normalized position %.4f outside 0..1", g.NormalizedCarPosition)
	bad(g.Status < StatusOff || g.Status > StatusPause, "status %d unknown", g.Status)
	bad(g.CompletedLaps < 0 || g.CompletedLaps > 10000, "completed laps %d implausible", g.CompletedLaps)

	if s != nil {
		bad(s.TrackSPlineLength < 100 || s.TrackSPlineLength > 30000,
			"track length %.1f m implausible — distance column will be wrong", s.TrackSPlineLength)
		bad(s.TrackName() == "", "track name empty")
		bad(s.CarModelName() == "", "car model empty")
	}
	return out
}
