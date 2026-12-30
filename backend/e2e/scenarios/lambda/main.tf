locals {
  timeout = 3
}

data "archive_file" "code" {
  type       = "zip"
  source_dir = "${path.module}/src"
  # In .terraform, which TowerCrane keeps: it cleans the rest of the folder
  # before applying a plan that waited for a "yes".
  output_path = "${path.module}/.terraform/code.zip"
}

resource "aws_iam_role" "this" {
  name = local.name
  assume_role_policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Action = "sts:AssumeRole", Principal = { Service = "lambda.amazonaws.com" } }]
  })
}

resource "aws_lambda_function" "this" {
  function_name    = local.name
  description      = "Says hello"
  role             = aws_iam_role.this.arn
  runtime          = "python3.12"
  handler          = "index.handler"
  filename         = data.archive_file.code.output_path
  source_code_hash = data.archive_file.code.output_base64sha256
  memory_size      = 128
  timeout          = local.timeout

  environment {
    variables = {
      GREETING = "hello"
    }
  }
}
