package world

import (
	"errors"
	"math"
	"testing"
)

func TestValidateRoomAudioInput(t *testing.T) {
	valid := RoomAudioInput{ExpectedRevision: 1, AudioURL: "https://media.example.test/room.mp3", Playing: true, SeekMS: 1200, Volume: 0.65}
	if err := validateRoomAudioInput(valid); err != nil {
		t.Fatalf("valid audio state rejected: %v", err)
	}
	invalid := []RoomAudioInput{
		{ExpectedRevision: 1, AudioURL: "http://media.example.test/a.mp3", Volume: 0.5},
		{ExpectedRevision: 1, AudioURL: "https://user:pass@media.example.test/a.mp3", Volume: 0.5},
		{ExpectedRevision: 1, AudioURL: "https://media.example.test/a.mp3#fragment", Volume: 0.5},
		{ExpectedRevision: 1, AudioURL: "https://media.example.test/a.mp3", SeekMS: -1, Volume: 0.5},
		{ExpectedRevision: 1, AudioURL: "https://media.example.test/a.mp3", Volume: math.NaN()},
		{ExpectedRevision: 1, AudioURL: "https://media.example.test/a.mp3", Volume: 1.01},
		{ExpectedRevision: 0, AudioURL: "https://media.example.test/a.mp3", Volume: 0.5},
		{ExpectedRevision: 1, AudioURL: "", Playing: true, Volume: 0.5},
	}
	for i, input := range invalid {
		if err := validateRoomAudioInput(input); !errors.Is(err, ErrRoomAudioInvalid) {
			t.Errorf("case %d: expected invalid state, got %v", i, err)
		}
	}
}
