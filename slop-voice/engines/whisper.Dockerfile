# Builds whisper.cpp's server, unmodified, and vulkan_cards beside it. trixie
# because bookworm's Vulkan headers are too old for it.
FROM debian:trixie-slim AS build
RUN apt-get update && apt-get install -y --no-install-recommends \
    g++ cmake make libvulkan-dev glslc spirv-headers ca-certificates
WORKDIR /src
ARG JOBS
COPY whisper.tgz vulkan_cards.c ./
RUN mkdir whisper && tar -xzf whisper.tgz -C whisper --strip-components=1
# For any x86-64 processor since 2013. libstdc++ is linked in, as the host's
# may be older.
RUN cmake -S whisper -B build -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF \
    -DCMAKE_EXE_LINKER_FLAGS="-static-libstdc++ -static-libgcc" \
    -DGGML_NATIVE=OFF -DGGML_AVX2=ON -DGGML_FMA=ON -DGGML_F16C=ON -DGGML_OPENMP=OFF \
    -DGGML_VULKAN=ON -DWHISPER_BUILD_TESTS=OFF \
  && cmake --build build --target whisper-server -j "${JOBS}" \
  && gcc -O2 -Wall -Werror -o vulkan_cards vulkan_cards.c -lvulkan

FROM scratch
COPY --from=build /src/build/bin/whisper-server /src/vulkan_cards /
COPY --from=build /src/whisper/LICENSE /whisper-LICENSE
