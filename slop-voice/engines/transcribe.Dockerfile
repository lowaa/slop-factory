# Builds transcribe-host, which is transcribe.cpp, unmodified, and transcribe_host.c.
# trixie because bookworm's Vulkan headers are too old for it.
FROM debian:trixie-slim AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
    g++ cmake make libvulkan-dev glslc spirv-headers ca-certificates
WORKDIR /src
ARG JOBS
COPY transcribe.tgz ./
RUN mkdir transcribe && tar -xzf transcribe.tgz -C transcribe --strip-components=1
# For any x86-64 processor since 2013.
RUN cmake -S transcribe -B build -DCMAKE_BUILD_TYPE=Release \
    -DGGML_NATIVE=OFF -DGGML_AVX2=ON -DGGML_FMA=ON -DGGML_F16C=ON \
    -DTRANSCRIBE_VULKAN=ON -DTRANSCRIBE_BUILD_TESTS=OFF -DTRANSCRIBE_BUILD_EXAMPLES=OFF \
  && cmake --build build --target transcribe -j "${JOBS}"
# MIT asks for each of these to go with the program.
RUN cd transcribe && for part in transcribe.cpp:. ggml:ggml miniz:src/third_party/miniz silero-vad:src/third_party/silero_vad; do \
    printf '=== %s\n\n' "${part%%:*}" && cat "${part#*:}/LICENSE" && echo || exit 1; \
  done > /src/transcribe-LICENSES.txt
# libstdc++ is linked in, as the host's may be older. The libraries need each other.
COPY transcribe_host.c ./
RUN gcc -std=gnu11 -O2 -Wall -Wextra -Werror -Itranscribe/include -c transcribe_host.c \
  && g++ -static-libstdc++ -static-libgcc -o transcribe-host transcribe_host.o \
    -Wl,--start-group $(find build -name '*.a') -Wl,--end-group -lvulkan -lpthread -ldl

FROM scratch
COPY --from=build /src/transcribe-host /src/transcribe-LICENSES.txt /
