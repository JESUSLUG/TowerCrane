package iac

import (
	"os"
	"reflect"
	"testing"
)

// testdata/plan-attributes.json is a real `tofu show -json`: a module "m"
// with a null_resource replaced (its triggers changed) and a terraform_data
// updated (its input changed).
func TestParsePlanJSONReadsAttributes(t *testing.T) {
	data, err := os.ReadFile("testdata/plan-attributes.json")
	if err != nil {
		t.Fatal(err)
	}
	changes, err := parsePlanJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]PlannedChange{}
	for _, c := range changes {
		got[c.Address] = c
	}
	r, d := got["module.m.null_resource.r"], got["module.m.terraform_data.d"]
	if !reflect.DeepEqual(r.Actions, []string{"delete", "create"}) || !reflect.DeepEqual(r.ConfigKeys, []string{"triggers"}) {
		t.Errorf("null_resource: actions %v, config keys %v", r.Actions, r.ConfigKeys)
	}
	if !reflect.DeepEqual(d.ConfigKeys, []string{"input"}) {
		t.Errorf("terraform_data config keys = %v (output and id are computed)", d.ConfigKeys)
	}
	if d.Before == nil || d.After == nil || d.AfterUnknown == nil {
		t.Errorf("before/after/after_unknown must be read: %+v", d)
	}
}
