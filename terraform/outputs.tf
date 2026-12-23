output "web_url" {
  description = "Публичный HTTPS-адрес веб-приложения"
  value       = "https://${yandex_api_gateway.gw.domain}"
}

output "bucket_name" {
  value = yandex_storage_bucket.notes.bucket
}

output "queue_name" {
  value = yandex_message_queue.jobs.name
}

output "ydb_database_path" {
  value = yandex_ydb_database_serverless.db.database_path
}

output "registry_id" {
  value = yandex_container_registry.reg.id
}

output "service_account_id" {
  value = yandex_iam_service_account.sa.id
}