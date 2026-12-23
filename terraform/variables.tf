variable "cloud_id" {
  type        = string
  description = "Идентификатор облака Yandex Cloud"
}

variable "folder_id" {
  type        = string
  description = "Идентификатор каталога Yandex Cloud"
}

variable "prefix" {
  type        = string
  default     = "vvot16"
  description = "Единый префикс имён всех ресурсов (prefix-name)"
}

variable "zone" {
  type        = string
  default     = "ru-central1-a"
  description = "Зона доступности по умолчанию"
}