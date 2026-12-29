package api

import (
	"testing"

	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
)

func TestConnectedCheck(t *testing.T) {
	isConnected := connectedCheck([]*models.Repository{{GitHubID: 1, FullName: "Acme/infra"}})
	for _, c := range []struct {
		id   int64
		name string
		want bool
	}{
		{1, "Acme/infra", true},
		{1, "Acme/renamed", true},
		{2, "acme/INFRA", true}, // deleted and created again
		{2, "Acme/apps", false},
	} {
		if got := isConnected(c.id, c.name); got != c.want {
			t.Errorf("%d %s: %v, want %v", c.id, c.name, got, c.want)
		}
	}
	if connectedCheck(nil)(1, "Acme/infra") {
		t.Error("nothing is connected")
	}
}
