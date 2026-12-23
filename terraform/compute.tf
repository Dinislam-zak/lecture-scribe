
resource "yandex_container_registry" "reg" {
  name      = "${var.prefix}-registry"
  folder_id = var.folder_id
}

locals {
  src_dir = "${path.module}/../src"

  web_files = setunion(
    fileset(local.src_dir, "go.*"),
    fileset(local.src_dir, "internal/**"),
    fileset(local.src_dir, "cmd/web/**"),
    fileset(local.src_dir, "docker/web.Dockerfile"),
  )

  worker_files = setunion(
    fileset(local.src_dir, "go.*"),
    fileset(local.src_dir, "internal/**"),
    fileset(local.src_dir, "cmd/worker/**"),
    fileset(local.src_dir, "docker/worker.Dockerfile"),
  )

  web_hash = substr(
    sha1(join("", [
      for f in local.web_files : filesha256("${local.src_dir}/${f}")
    ])),
    0,
    16
  )

  worker_hash = substr(
    sha1(join("", [
      for f in local.worker_files : filesha256("${local.src_dir}/${f}")
    ])),
    0,
    16
  )

  web_image = "cr.yandex/${yandex_container_registry.reg.id}/${var.prefix}-web:${local.web_hash}"

  worker_image = "cr.yandex/${yandex_container_registry.reg.id}/${var.prefix}-worker:${local.worker_hash}"

  common_env = {
    YDB_ENDPOINT = "grpcs://ydb.serverless.yandexcloud.net:2135"
    YDB_DATABASE = yandex_ydb_database_serverless.db.database_path
    BUCKET       = yandex_storage_bucket.notes.bucket
    QUEUE_NAME   = yandex_message_queue.jobs.name
    FOLDER_ID    = var.folder_id
    S3_ENDPOINT  = "https://storage.yandexcloud.net"
    YMQ_ENDPOINT = "https://message-queue.api.cloud.yandex.net"
  }
}

resource "terraform_data" "build_images" {
  triggers_replace = [
    local.web_hash,
    local.worker_hash,
  ]

  depends_on = [
    yandex_container_registry.reg
  ]

  provisioner "local-exec" {
    interpreter = ["/bin/bash", "-c"]

    command = <<-EOT
      set -Eeuo pipefail

      if [ -z "$YC_TOKEN" ]; then
        echo "YC_TOKEN is not set"
        exit 1
      fi

      umask 077

      export DOCKER_CONFIG="$(mktemp -d)"

      BUILDER_NAME="lecture-scribe-buildkit"

      cleanup() {
        echo "Cleaning up temporary BuildKit builder..."

        docker buildx rm "$BUILDER_NAME" >/dev/null 2>&1 || true

        rm -rf "$DOCKER_CONFIG"
      }

      trap cleanup EXIT

      # Remove a leftover builder from an interrupted previous run.
      if docker buildx inspect "$BUILDER_NAME" >/dev/null 2>&1; then
        docker buildx rm "$BUILDER_NAME"
      fi

      echo "Logging in to Yandex Container Registry..."

      printf '%s' "$YC_TOKEN" | docker login \
        --username iam \
        --password-stdin \
        cr.yandex

      echo "Creating isolated BuildKit builder..."

      docker buildx create \
        --name "$BUILDER_NAME" \
        --driver docker-container \
        --use

      docker buildx inspect "$BUILDER_NAME" --bootstrap

      echo "Building and pushing WEB image..."

      docker buildx build \
        --no-cache \
        --provenance=false \
        --push \
        -f "${local.src_dir}/docker/web.Dockerfile" \
        -t "${local.web_image}" \
        "${local.src_dir}"

      echo "WEB image successfully pushed."

      echo "Building and pushing WORKER image..."

      docker buildx build \
        --no-cache \
        --provenance=false \
        --push \
        -f "${local.src_dir}/docker/worker.Dockerfile" \
        -t "${local.worker_image}" \
        "${local.src_dir}"

      echo "WORKER image successfully pushed."

      echo "Both images successfully built and pushed."
    EOT
  }
}

# Remove images before deleting the registry.
resource "terraform_data" "cleanup_registry_images" {
  input = yandex_container_registry.reg.id

  depends_on = [
    yandex_container_registry.reg
  ]

  provisioner "local-exec" {
    when        = destroy
    interpreter = ["/bin/bash", "-c"]

    command = <<-EOT
      set -eu

      REGISTRY_ID="${self.input}"

      echo "Cleaning Docker images from registry: $REGISTRY_ID"

      while true; do
        IMAGE_IDS="$(yc container image list \
          --registry-id "$REGISTRY_ID" \
          --format json | jq -r '.[].id')"

        if [ -z "$IMAGE_IDS" ]; then
          break
        fi

        while IFS= read -r IMAGE_ID; do
          [ -z "$IMAGE_ID" ] && continue

          echo "Deleting image: $IMAGE_ID"
          yc container image delete "$IMAGE_ID"
        done <<< "$IMAGE_IDS"
      done

      echo "Registry images successfully deleted."
    EOT
  }
}

resource "yandex_serverless_container" "web" {
  name               = "${var.prefix}-web"
  memory             = 512
  cores              = 1
  core_fraction      = 100
  execution_timeout  = "60s"
  concurrency        = 1
  service_account_id = yandex_iam_service_account.sa.id

  image {
    url         = local.web_image
    environment = local.common_env
  }

  secrets {
    id                   = yandex_lockbox_secret.s3.id
    version_id           = yandex_lockbox_secret_version.s3.id
    environment_variable = "S3_ACCESS_KEY_ID"
    key                  = "access_key"
  }

  secrets {
    id                   = yandex_lockbox_secret.s3.id
    version_id           = yandex_lockbox_secret_version.s3.id
    environment_variable = "S3_SECRET_ACCESS_KEY"
    key                  = "secret_key"
  }

  depends_on = [
    terraform_data.build_images,
    terraform_data.cleanup_registry_images,
    time_sleep.wait_iam,
    yandex_lockbox_secret_version.s3,
  ]
}

resource "yandex_serverless_container" "worker" {
  name               = "${var.prefix}-worker"
  memory             = 2048
  cores              = 1
  core_fraction      = 100
  execution_timeout  = "600s"
  concurrency        = 1
  service_account_id = yandex_iam_service_account.sa.id

  image {
    url         = local.worker_image
    environment = local.common_env
  }

  secrets {
    id                   = yandex_lockbox_secret.s3.id
    version_id           = yandex_lockbox_secret_version.s3.id
    environment_variable = "S3_ACCESS_KEY_ID"
    key                  = "access_key"
  }

  secrets {
    id                   = yandex_lockbox_secret.s3.id
    version_id           = yandex_lockbox_secret_version.s3.id
    environment_variable = "S3_SECRET_ACCESS_KEY"
    key                  = "secret_key"
  }

  depends_on = [
    terraform_data.build_images,
    terraform_data.cleanup_registry_images,
    time_sleep.wait_iam,
    yandex_lockbox_secret_version.s3,
  ]
}

resource "yandex_function_trigger" "jobs" {
  name = "${var.prefix}-jobs-trigger"

  container {
    id                 = yandex_serverless_container.worker.id
    service_account_id = yandex_iam_service_account.sa.id
  }

  message_queue {
    queue_id           = yandex_message_queue.jobs.arn
    service_account_id = yandex_iam_service_account.sa.id
    batch_size         = 1
    batch_cutoff       = 1
    visibility_timeout = 900
  }

  depends_on = [
    time_sleep.wait_iam
  ]
}

resource "yandex_api_gateway" "gw" {
  name = "${var.prefix}-gw"

  spec = templatefile("${path.module}/apigw.yaml.tftpl", {
    container_id       = yandex_serverless_container.web.id
    service_account_id = yandex_iam_service_account.sa.id
  })

  depends_on = [
    time_sleep.wait_iam
  ]
}

resource "time_sleep" "wait_iam" {
  depends_on      = [yandex_resourcemanager_folder_iam_member.sa_roles]
  create_duration = "90s"
}
