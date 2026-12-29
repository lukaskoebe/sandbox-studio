FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl gcc libc6-dev libx11-dev \
      iproute2 procps python3-pil fonts-dejavu-core mate-backgrounds x11-utils xkb-data x11-xkb-utils
COPY bench.c pictures.py /src/
RUN gcc -O2 -Wall -o /usr/local/bin/bench /src/bench.c -lX11 && mkdir /pics && python3 /src/pictures.py
