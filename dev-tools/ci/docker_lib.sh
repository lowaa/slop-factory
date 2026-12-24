# shellcheck shell=bash
# docker_build, for the scripts that build a test image on Docker Official
# Images (golang, node). Sourced.
#
# Each of these registries serves those images under the same digests, and
# each refuses anonymous pulls from CI's shared addresses at times (Docker
# Hub's pull limit, ECR Public's data limit): a build tries them in turn. The
# Dockerfiles name their bases as ${LIBRARY}/<image>, defaulting to the first.
DOCKER_LIBRARIES=(mirror.gcr.io/library public.ecr.aws/docker/library docker.io/library)

# docker_build ARGS...: `docker build ARGS`, once with each of
# DOCKER_LIBRARIES as the LIBRARY build argument, until one succeeds. A
# failure there may be a registry or the network, not the image: retrying
# costs a minute, a red run costs more. DOCKER_BUILD_BACKOFF is the pause
# before the next, times its number (default 10 seconds).
docker_build() {
  local i n="${#DOCKER_LIBRARIES[@]}"
  for ((i = 0; i < n; i++)); do
    ((i == 0)) || sleep $((i * ${DOCKER_BUILD_BACKOFF:-10}))
    docker build --build-arg "LIBRARY=${DOCKER_LIBRARIES[i]}" "$@" && return 0
    echo "docker_build: build failed with ${DOCKER_LIBRARIES[i]}'s images (attempt $((i + 1))/${n})" >&2
  done
  return 1
}
