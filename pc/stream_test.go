package main

import (
	"errors"
	"io"
	"testing"
)

func TestEncoderFailed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stderr string
		err    error
		worked bool
		want   bool
	}{
		{"lock screen", "[Parsed_ddagrab_0 @ 0] Desktop duplication access denied", io.EOF, true, false},
		{"lock screen before the first picture", "[Parsed_ddagrab_0 @ 0] Desktop duplication access denied", io.EOF, false, false},
		{"screen lost", "[Parsed_ddagrab_0 @ 0] AcquireNextFrame failed: 887a0026", io.EOF, true, false},
		{"lock screen, basic capture", "[in#0/gdigrab @ 0] Failed to capture image (error 5)", io.EOF, true, false},
		{"sleeping screen", "", errNoVideo, true, false},
		{"never gave a picture", "", errNoVideo, false, true},
		{"missing AMD driver", "[AMF @ 0] DLL amfrt64.dll failed to open", io.EOF, false, true},
		{"broken after working", "[h264_nvenc @ 0] OpenEncodeSessionEx failed", io.EOF, true, true},
		{"other error", "", errors.New("unexpected codec 3"), true, true},
	} {
		err := tc.err
		if captureBlocked(tc.stderr) {
			err = errBlocked
		}
		if got := encoderFailed(err, tc.worked); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
