package api

import (
	"testing"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
)

func TestStatusForOperation(t *testing.T) {
	for _, c := range []struct {
		op   *db.Operation
		want string
	}{
		{nil, "unknown"},
		{&db.Operation{Type: "plan", Status: "running"}, "running"},
		{&db.Operation{Type: "plan", Status: "success", HasChanges: true}, "out-of-sync"},
		{&db.Operation{Type: "plan", Status: "success"}, "synced"},
		{&db.Operation{Type: "plan", Status: "failed"}, "error"},
		{&db.Operation{Type: "apply", Status: "success"}, "synced"},
		{&db.Operation{Type: "destroy", Status: "success"}, "destroyed"},
	} {
		if got := statusForOperation(c.op); got != c.want {
			t.Errorf("%+v = %s, want %s", c.op, got, c.want)
		}
	}
}
