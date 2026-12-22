package manifest

// GroupVariable is the OpenTofu variable TowerCrane sets to the instance's
// group, so code that runs in several groups can keep one state per group:
//
//	backend "s3" { key = "${var.towercrane_group}/vpc/terraform.tfstate" }
const GroupVariable = "towercrane_group"
