IMAGE := gitlab-restic-drive
BUILD_FLAGS ?=
.PHONY: demo restore chaos test build monitoring clean

build:
	docker build $(BUILD_FLAGS) --target demo -t $(IMAGE):demo .

demo restore chaos: build
	docker run --rm --network none --cap-drop ALL --read-only --tmpfs /tmp:rw,nosuid,nodev,size=512m $(IMAGE):demo $@

test:
	docker build $(BUILD_FLAGS) --target tests -t $(IMAGE):tests .
	docker run --rm --network none $(IMAGE):tests

monitoring:
	docker compose up -d

clean:
	docker compose down --volumes
	docker image rm $(IMAGE):tests $(IMAGE):demo || true
