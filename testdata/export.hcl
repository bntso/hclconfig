message = "${service.web.code}-${env("HCLCONFIG_TEST_ENV")}"
big = 18446744073709551617
nothing = null
empty = []
object = {}
enabled = true
service "web" {
  code = "001"
}
service "api" {
  code = "001"
  endpoint "public" "https" {
    port = 443
  }
}
secret = CIPHER("ZpSqxUwzIokrPXi1Hox4kD7RcJ0soYFx55TlqX4LZCRdJPk0qBYQ9uJ2")
service "api" {
  code = "003"
  endpoint "public" "https" {
    port = 8443
  }
}
service {
  code = "unlabeled"
}
service "label.with [punctuation]" {
  code = "punctuation"
}
service "$unlabeled" {
  code = "literal dollar"
}
service "" {
  code = "empty label"
}
route "api" {
  port = 80
}
route "api" "v1" {
  port = 81
}
route "api" "$blocks" {
  port = 82
}
job {
  enabled = true
}
job {
  enabled = false
}
escaped = "  café 🚀\\path\nline\tend\r"
keys = {
  "" = "empty"
  "a.b" = "dotted"
  "a" = { b = "nested" }
  "x:y=z" = "separators"
  "#note" = "comment"
}
ordinary = [{ value = null }]
