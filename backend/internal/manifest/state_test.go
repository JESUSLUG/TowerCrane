package manifest

import (
	"strings"
	"testing"
)

func TestGroupVariableIsReserved(t *testing.T) {
	app := "apiVersion: towercrane.io/v1alpha1\nkind: Application\nmetadata:\n  name: vpc\nspec:\n  source:\n    path: vpc\n" +
		"  variables:\n    towercrane_group: prod\n"
	if _, err := Parse("a.yaml", []byte(app)); err == nil || !strings.Contains(err.Error(), "set by TowerCrane") {
		t.Fatalf("got %v", err)
	}
}
