resource "yandex_ydb_database_serverless" "db" {
  name                = "${var.prefix}-db"
  location_id         = "ru-central1"
  deletion_protection = false
}

resource "yandex_storage_bucket" "notes" {
  bucket        = "${var.prefix}-notes"
  access_key    = yandex_iam_service_account_static_access_key.sa_key.access_key
  secret_key    = yandex_iam_service_account_static_access_key.sa_key.secret_key
  force_destroy = true

  anonymous_access_flags {
    read = false
    list = false
  }

  versioning {
    enabled = false
  }

  lifecycle_rule {
    id      = "tmp-expiration"
    enabled = true
    filter {
      prefix = "tmp/"
    }
    expiration {
      days = 1
    }
  }

  depends_on = [
    yandex_resourcemanager_folder_iam_member.sa_roles["storage.admin"],
    yandex_iam_service_account_static_access_key.sa_key,
    time_sleep.wait_iam,
  ]
}

resource "yandex_message_queue" "dlq" {
  name                       = "${var.prefix}-dlq"
  access_key                 = yandex_iam_service_account_static_access_key.sa_key.access_key
  secret_key                 = yandex_iam_service_account_static_access_key.sa_key.secret_key
  visibility_timeout_seconds = 900
  message_retention_seconds  = 1209600

  depends_on = [
    yandex_resourcemanager_folder_iam_member.sa_roles["ymq.admin"],
    yandex_iam_service_account_static_access_key.sa_key,
    time_sleep.wait_iam,
  ]
}

resource "yandex_message_queue" "jobs" {
  name                       = "${var.prefix}-jobs"
  access_key                 = yandex_iam_service_account_static_access_key.sa_key.access_key
  secret_key                 = yandex_iam_service_account_static_access_key.sa_key.secret_key
  visibility_timeout_seconds = 900
  message_retention_seconds  = 86400
  redrive_policy = jsonencode({
    deadLetterTargetArn = yandex_message_queue.dlq.arn
    maxReceiveCount     = 3
  })

  depends_on = [
    yandex_resourcemanager_folder_iam_member.sa_roles["ymq.admin"],
    yandex_iam_service_account_static_access_key.sa_key,
    time_sleep.wait_iam,
  ]
}