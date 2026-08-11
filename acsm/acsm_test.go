package acsm

import (
	"reflect"
	"testing"
)

// The C structs use 4-byte members and wchar_t arrays, so Go's layout rules and
// MSVC's default packing agree. These tables pin that agreement: if a field is
// ever inserted or retyped, the mismatch surfaces here rather than as
// plausible-looking telemetry.

func TestPhysicsLayout(t *testing.T) {
	checkOffsets(t, Physics{}, 56, map[string]uintptr{
		"PacketID": 0, "Gas": 4, "Brake": 8, "Fuel": 12, "Gear": 16,
		"RPMs": 20, "SteerAngle": 24, "SpeedKmh": 28, "Velocity": 32, "AccG": 44,
	})
}

func TestGraphicsLayout(t *testing.T) {
	checkOffsets(t, Graphics{}, 264, map[string]uintptr{
		"PacketID": 0, "Status": 4, "Session": 8,
		"CurrentTime": 12, "LastTime": 42, "BestTime": 72, "Split": 102,
		"CompletedLaps": 132, "Position": 136, "ICurrentTime": 140,
		"ILastTime": 144, "IBestTime": 148, "SessionTimeLeft": 152,
		"DistanceTraveled": 156, "IsInPit": 160, "CurrentSectorIndex": 164,
		"LastSectorTime": 168, "NumberOfLaps": 172, "TyreCompound": 176,
		"ReplayTimeMultiplier": 244, "NormalizedCarPosition": 248,
		"CarCoordinates": 252,
	})
}

func TestStaticLayout(t *testing.T) {
	checkOffsets(t, Static{}, 592, map[string]uintptr{
		"SMVersion": 0, "ACVersion": 30, "NumberOfSessions": 60, "NumCars": 64,
		"CarModel": 68, "Track": 134, "PlayerName": 200, "PlayerSurname": 266,
		"PlayerNick": 332, "SectorCount": 400, "MaxTorque": 404, "MaxPower": 408,
		"MaxRPM": 412, "MaxFuel": 416, "SuspensionMaxTravel": 420,
		"TyreRadius": 436, "MaxTurboBoost": 452, "PenaltiesEnabled": 464,
		"HasKERS": 504, "KersMaxJ": 508, "EngineBrakeSettingsCount": 512,
		"ErsPowerControllerCount": 516,
		// The field that turns normalized position into metres.
		"TrackSPlineLength": 520, "TrackConfiguration": 524,
	})
}

func checkOffsets(t *testing.T, v any, wantSize uintptr, want map[string]uintptr) {
	t.Helper()
	typ := reflect.TypeOf(v)
	if got := typ.Size(); got != wantSize {
		t.Errorf("sizeof(%s) = %d, want %d", typ.Name(), got, wantSize)
	}
	for name, off := range want {
		f, ok := typ.FieldByName(name)
		if !ok {
			t.Errorf("%s has no field %s", typ.Name(), name)
			continue
		}
		if f.Offset != off {
			t.Errorf("%s.%s at offset %d, want %d", typ.Name(), name, f.Offset, off)
		}
	}
}

func TestWstr(t *testing.T) {
	for _, tt := range []struct {
		in   []uint16
		want string
	}{
		{[]uint16{'k', 's', 0, 'x', 'x'}, "ks"},
		{[]uint16{0}, ""},
		{[]uint16{'a', 'b'}, "ab"}, // no terminator: consume the whole field
	} {
		if got := wstr(tt.in); got != tt.want {
			t.Errorf("wstr(%v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestNewSample(t *testing.T) {
	p := &Physics{Gas: 0.5, Brake: 0.25, Gear: 4, RPMs: 7000, SteerAngle: -0.1,
		SpeedKmh: 180, AccG: [3]float32{1.5, 0.1, -2.0}}
	g := &Graphics{CompletedLaps: 2, ICurrentTime: 91234,
		NormalizedCarPosition: 0.5, CarCoordinates: [3]float32{10, 20, 30}}

	s := NewSample(p, g, 20832)
	if s.Distance != 10416 {
		t.Errorf("Distance = %v, want 10416 (0.5 of a 20832 m lap)", s.Distance)
	}
	// The sim reports 0=reverse and 1=neutral; the CSV should read as a dashboard.
	if s.Gear != 3 {
		t.Errorf("Gear = %d, want 3 for raw 4", s.Gear)
	}
	if s.LatG != 1.5 || s.LongG != -2.0 {
		t.Errorf("LatG/LongG = %v/%v, want 1.5/-2 (accG[0] and accG[2])", s.LatG, s.LongG)
	}
	if got := len(s.Record()); got != len(Columns) {
		t.Fatalf("Record() has %d fields, Columns has %d", got, len(Columns))
	}
}

func TestGearNeutralAndReverse(t *testing.T) {
	for raw, want := range map[int32]int32{0: -1, 1: 0, 2: 1, 7: 6} {
		got := NewSample(&Physics{Gear: raw}, &Graphics{}, 1).Gear
		if got != want {
			t.Errorf("raw gear %d -> %d, want %d", raw, got, want)
		}
	}
}

func TestProblems(t *testing.T) {
	good := &Physics{Gas: 1, Brake: 0, SpeedKmh: 250, RPMs: 8000, Gear: 5,
		AccG: [3]float32{2, 1, -3}}
	goodG := &Graphics{Status: StatusLive, NormalizedCarPosition: 0.3, CompletedLaps: 1}
	goodS := &Static{TrackSPlineLength: 20832}
	copy(goodS.Track[:], []uint16{'k', 's'})
	copy(goodS.CarModel[:], []uint16{'c', 'a', 'r'})

	if p := Problems(good, goodG, goodS); len(p) != 0 {
		t.Errorf("plausible telemetry flagged: %v", p)
	}

	// Garbage of the kind a wrong offset produces.
	bad := &Physics{Gas: 1e9, Brake: -5, SpeedKmh: 90000, RPMs: -3, Gear: 99,
		AccG: [3]float32{500, 0, 0}}
	badG := &Graphics{Status: 77, NormalizedCarPosition: 12345}
	badS := &Static{TrackSPlineLength: 3e8}
	if p := Problems(bad, badG, badS); len(p) < 6 {
		t.Errorf("only %d problems reported for garbage input: %v", len(p), p)
	}
}
