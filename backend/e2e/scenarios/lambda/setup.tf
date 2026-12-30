terraform {
  required_providers {
    aws     = { source = "hashicorp/aws", version = "~> 5.0" }
    archive = { source = "hashicorp/archive", version = "~> 2.0" }
  }

  # On TowerCrane's disk, one per group.
  backend "local" {
    path = "${local.name}.tfstate"
  }
}

variable "name" {
  type = string
}

# Set by TowerCrane in an Application with groups.
variable "towercrane_group" {
  type    = string
  default = ""
}

locals {
  name = var.towercrane_group == "" ? var.name : "${var.name}-${var.towercrane_group}"
}

provider "aws" {}
