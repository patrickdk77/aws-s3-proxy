SHORT_SHA1 := $(shell git rev-parse --short HEAD)
DATE := $(shell date -u +'%Y-%m-%dT%H:%M:%Sz')
VER := $(shell git describe --tags --abbrev=0)
DOCK_REPO := patrickdk/s3-proxy

export DOCKERFILE_PATH=Dockerfile
export DOCKER_REPO=$(DOCK_REPO)
export GIT_SHORT_SHA1=$(SHORT_SHA1)
export GIT_VERSION=$(VER)
export GIT_VERSION_MAJOR=$(shell echo $(VER) | cut -f1 -d.)
export GIT_VERSION_MINOR=$(shell echo $(VER) | cut -f2 -d.)
export IMAGE_NAME=$(DOCKER_REPO):$(VER)

all: buildx

buildx: deps
	docker buildx build --pull --push \
		--platform linux/amd64,linux/arm64 \
		--build-arg BUILD_GOOS=linux \
		--build-arg BUILD_DATE=$(DATE) \
		--build-arg BUILD_REF=${GIT_SHORT_SHA1} \
		--build-arg BUILD_VERSION=${GIT_VERSION} \
		--build-arg BUILD_REPO=${BUILD_REPO} \
		--file ${DOCKERFILE_PATH} \
		--tag ${IMAGE_NAME} \
		.
	skopeo copy --all docker://${IMAGE_NAME} docker://${DOCKER_REPO}:${GIT_VERSION_MAJOR}
	skopeo copy --all docker://${IMAGE_NAME} docker://${DOCKER_REPO}:${GIT_VERSION_MAJOR}.${GIT_VERSION_MINOR}
	skopeo copy --all docker://${IMAGE_NAME} docker://${DOCKER_REPO}:latest


update:
	GOPROXY=direct go get -u
	GOPROXY=direct go mod tidy

deps:
	GOPROXY=direct go mod vendor
#	@docker run --rm -it -e GOPROXY=direct -v "${PWD}:/go/src/github.com/patrickdk77/aws-s3-proxy/" \
#			-w /go/src/github.com/patrickdk77/aws-s3-proxy/ \
#			golang:alpine3.21 sh -c 'apk --no-cache add git && go mod vendor'

up:
	@docker compose up -d

logs:
	@docker compose logs -f

down:
	@docker compose down -v

test:
	@docker run --rm -it -v "${PWD}:/go/src/github.com/patrickdk77/aws-s3-proxy/" \
			-w /go/src/github.com/patrickdk77/aws-s3-proxy/ \
	    golangci/golangci-lint:latest-alpine \
			golangci-lint run --config .golangci.yml
	@docker run --rm -it -v "${PWD}:/go/src/github.com/patrickdk77/aws-s3-proxy/" \
			-w /go/src/github.com/patrickdk77/aws-s3-proxy/ \
			golangci/golangci-lint:latest-alpine \
			sh -c "go list ./... | grep -v /vendor/ | xargs go test -p 1 -count=1"

#build:
#	@docker run --rm -it -v "${PWD}:/go/src/github.com/patrickdk77/aws-s3-proxy/" \
#			-w /go/src/github.com/patrickdk77/aws-s3-proxy/ \
#			supinf/go-gox:1.11 --osarch "linux/amd64" \
#			-ldflags "-s -w" -output "dist/{{.OS}}_{{.Arch}}"


