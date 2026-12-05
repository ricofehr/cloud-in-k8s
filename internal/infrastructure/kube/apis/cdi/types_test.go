package cdi

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestFailure(t *testing.T) {
	running := func(message string) []Condition {
		return []Condition{{Type: ConditionRunning, Status: corev1.ConditionFalse, Reason: "Error", Message: message}}
	}
	cases := map[string]struct {
		status      DataVolumeStatus
		wantFailed  bool
		wantMessage string
	}{
		"being populated":             {DataVolumeStatus{Phase: "ImportInProgress"}, false, ""},
		"one failed attempt":          {DataVolumeStatus{Phase: "ImportInProgress", RestartCount: 1, Conditions: running("connection reset")}, false, ""},
		"keeps failing":               {DataVolumeStatus{Phase: "ImportInProgress", RestartCount: 3, Conditions: running("checksum mismatch")}, true, "checksum mismatch"},
		"given up by CDI":             {DataVolumeStatus{Phase: PhaseFailed}, true, "the volume could not be populated"},
		"populated at once":           {DataVolumeStatus{Phase: PhaseSucceeded}, false, ""},
		"populated after three tries": {DataVolumeStatus{Phase: PhaseSucceeded, RestartCount: 3, Conditions: running("connection reset")}, false, ""},
	}
	for name, tc := range cases {
		message, failed := (&DataVolume{Status: tc.status}).Failure()
		if failed != tc.wantFailed || (failed && message != tc.wantMessage) {
			t.Errorf("%s: got %q, %v; want %q, %v", name, message, failed, tc.wantMessage, tc.wantFailed)
		}
	}
}
