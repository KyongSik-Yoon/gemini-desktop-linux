package proto

import "testing"

func TestComputerUseCapabilitiesOnlyWhenAsked(t *testing.T) {
	caps := func(on bool) map[uint64]bool {
		fields, err := ParseFields(EncodeDesktopDeviceInfo(DesktopDeviceParams{DeviceID: "D", ComputerUse: on}))
		if err != nil {
			t.Fatal(err)
		}
		out := map[uint64]bool{}
		for _, f := range fields {
			if f.Num == 7 {
				out[f.Varint] = true
			}
		}
		return out
	}
	off, on := caps(false), caps(true)
	for _, id := range []uint64{492, 548, 631} {
		if off[id] || !on[id] {
			t.Errorf("capability %d: 꺼짐=%v 켜짐=%v", id, off[id], on[id])
		}
	}
	if len(off) != 6 || len(on) != 9 {
		t.Errorf("capability 개수: %d, %d", len(off), len(on))
	}
}

func TestComputerUseGate(t *testing.T) {
	packed := NewBuilder()
	packed.AppendBytes(19, []byte{99, 0xAF, 0x01}) // 99, 175
	single := NewBuilder()
	single.AppendInt32(19, 99)
	hash := NewBuilder()
	hash.AppendString(36, "c0ffee") // 기능 번호가 아니다
	for name, tc := range map[string]struct {
		data        []byte
		open, known bool
	}{"packed": {packed.Bytes(), true, true}, "열리지 않음": {single.Bytes(), false, true}, "목록 없음": {nil, false, false}, "해시만 있음": {hash.Bytes(), false, false}} {
		res, err := DecodeGetUserStatusResponse(tc.data)
		if err != nil {
			t.Fatal(err)
		}
		if open, known := res.ComputerUseGate(); open != tc.open || known != tc.known {
			t.Errorf("%s: open=%v known=%v", name, open, known)
		}
	}
}
