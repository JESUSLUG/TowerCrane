# Another function, to see what happens when it is removed.
resource "aws_lambda_function" "extra" {
  function_name    = "${local.name}-extra"
  role             = aws_iam_role.this.arn
  runtime          = "python3.12"
  handler          = "index.handler"
  filename         = data.archive_file.code.output_path
  source_code_hash = data.archive_file.code.output_base64sha256

  environment {
    variables = {
      GREETING = "extra"
    }
  }
}
