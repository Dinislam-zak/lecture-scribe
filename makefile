.PHONY: docker-status docker-wipe tf-init tf-plan tf-apply tf-destroy

docker-status:
	@echo "=== Containers ==="
	@docker ps -a
	@echo "=== Images ==="
	@docker image ls -a
	@echo "=== Volumes ==="
	@docker volume ls
	@echo "=== Build cache ==="
	@docker builder du

docker-wipe:
	@echo "WARNING: This will delete ALL local Docker containers, images, volumes, networks and build caches."
	@read -r -p "Type WIPE to continue: " answer; \
	if [ "$$answer" != "WIPE" ]; then \
		echo "Cancelled."; \
		exit 1; \
	fi
	@echo "Stopping and removing all containers..."
	@containers="$$(docker ps -aq)"; \
	if [ -n "$$containers" ]; then \
		docker rm -f $$containers; \
	fi
	@echo "Removing all unused Docker resources..."
	@docker system prune --all --volumes --force
	@echo "Removing classic builder cache..."
	@docker builder prune --all --force
	@echo "Removing BuildKit/buildx cache..."
	@if docker buildx version >/dev/null 2>&1; then \
		docker buildx prune --all --force; \
	else \
		echo "Buildx is not installed; skipping."; \
	fi
	@echo "Docker cleanup completed."
	@echo "=== Remaining images ==="
	@docker image ls -a
	@echo "=== Remaining containers ==="
	@docker ps -a
	@echo "=== Remaining volumes ==="
	@docker volume ls

TF_DIR := terraform

tf-init:
	terraform -chdir=$(TF_DIR) init

tf-plan:
	terraform -chdir=$(TF_DIR) plan

tf-apply:
	terraform -chdir=$(TF_DIR) apply

tf-destroy:
	terraform -chdir=$(TF_DIR) destroy