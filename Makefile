IMAGE := gitlab-restic-drive
BUILD_FLAGS ?=
RELEASE_DIR ?= dist/v1.0.1
.PHONY: demo restore chaos test build monitoring clean

build:
	docker build $(BUILD_FLAGS) --target demo -t $(IMAGE):demo .

demo restore chaos: build
	./deploy/verify-artifact "$(RELEASE_DIR)"
	docker run --rm --network none --cap-drop ALL --read-only \
		--tmpfs /tmp:rw,nosuid,nodev,size=512m \
		--mount "type=bind,source=$(abspath $(RELEASE_DIR))/restic-drive-linux-amd64,target=/usr/local/bin/restic-drive,readonly" \
		$(IMAGE):demo $@

test:
	docker build $(BUILD_FLAGS) --target tests -t $(IMAGE):tests .
	docker run --rm --network none $(IMAGE):tests

monitoring:
	docker compose up -d

clean:
	docker compose down --volumes
	docker image rm $(IMAGE):tests $(IMAGE):demo || true
