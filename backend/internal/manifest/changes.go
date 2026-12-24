package manifest

import (
	"reflect"

	"gopkg.in/yaml.v3"
)

// Changes compares two versions of a manifest.
//
// plan: something a plan depends on changed (the code, its variables, the
// engine, where the state is, the cloud account...).
//
// policy: something changed that decides what happens with a plan, or that
// can unblock one (syncPolicy, editScope, a Group's after, a project's
// sources and cloud accounts).
//
// Neither: what people see (descriptions, labels), a project's access, or the
// other groups of an Application. A version that can't be read counts as both.
func Changes(before, after string) (plan, policy bool) {
	kind := kindOf([]byte(after))
	if kindOf([]byte(before)) != kind {
		return true, true
	}
	switch kind {
	case "Application":
		var a, b Application
		if !decodeBoth(before, after, &a, &b) {
			return true, true
		}
		policy = !reflect.DeepEqual(a.Spec.SyncPolicy, b.Spec.SyncPolicy) || !reflect.DeepEqual(a.Spec.EditScope, b.Spec.EditScope)
		for _, s := range []*Spec{&a.Spec, &b.Spec} {
			s.SyncPolicy, s.EditScope, s.Display = SyncPolicy{}, EditScope{}, Display{}
			s.Group, s.Groups, s.Labels = "", nil, nil // a new group is a new instance
		}
		return !reflect.DeepEqual(a, b), policy
	case "Group":
		var a, b Group
		if !decodeBoth(before, after, &a, &b) {
			return true, true
		}
		policy = !reflect.DeepEqual(a.Spec.After, b.Spec.After)
		return a.Metadata != b.Metadata || a.Spec.CloudAccount != b.Spec.CloudAccount, policy
	case KindProject:
		var a, b ProjectManifest
		if !decodeBoth(before, after, &a, &b) {
			return true, true
		}
		policy = !reflect.DeepEqual(a.Spec.Sources, b.Spec.Sources) || !reflect.DeepEqual(a.Spec.CloudAccounts, b.Spec.CloudAccounts) ||
			a.Spec.CommitLocalState != b.Spec.CommitLocalState
		ea, errA := ProjectEngine(before)
		eb, errB := ProjectEngine(after)
		return errA != nil || errB != nil || ea != eb, policy
	}
	return true, true
}

func decodeBoth(before, after string, a, b any) bool {
	return yaml.Unmarshal([]byte(before), a) == nil && yaml.Unmarshal([]byte(after), b) == nil
}
