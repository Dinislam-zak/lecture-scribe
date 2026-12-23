resource "yandex_iam_service_account" "sa" {
  name      = "${var.prefix}-sa"
  folder_id = var.folder_id
}

resource "yandex_resourcemanager_folder_iam_member" "sa_roles" {
  for_each = toset([
    "ydb.editor",
    "ymq.admin",
    "storage.editor",
    "ai.speechkit-stt.user",
    "ai.languageModels.user",
    "lockbox.payloadViewer",
    "serverless.containers.invoker",
    "container-registry.images.puller",
  ])
  folder_id = var.folder_id
  role      = each.key
  member    = "serviceAccount:${yandex_iam_service_account.sa.id}"
}

resource "yandex_iam_service_account_static_access_key" "sa_key" {
  service_account_id = yandex_iam_service_account.sa.id
  description        = "S3 / YMQ static key for ${var.prefix}"
}

resource "yandex_lockbox_secret" "s3" {
  name      = "${var.prefix}-s3-keys"
  folder_id = var.folder_id
}

resource "yandex_lockbox_secret_version" "s3" {
  secret_id = yandex_lockbox_secret.s3.id
  entries {
    key        = "access_key"
    text_value = yandex_iam_service_account_static_access_key.sa_key.access_key
  }
  entries {
    key        = "secret_key"
    text_value = yandex_iam_service_account_static_access_key.sa_key.secret_key
  }
}