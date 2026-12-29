FROM bench-common
RUN dpkg-query -W | sort > /before; du -sxk / | cut -f1 > /before.kb
RUN curl -fsSL -o /tmp/k.deb https://github.com/kasmtech/KasmVNC/releases/download/v1.5.2/kasmvncserver_debian_trixie_1.5.2_amd64.deb \
 && echo "6ed957163275088a5ce52b525f82f145014e3289699d576ce26745a4249407f8  /tmp/k.deb" | sha256sum -c \
 && apt-get install -y --no-install-recommends /tmp/k.deb && rm /tmp/k.deb
RUN du -sxk / | cut -f1 > /after.kb; dpkg-query -W | sort > /after; dpkg -L kasmvncserver | grep bin/
COPY kasm/start.sh /start.sh
CMD ["bash", "/start.sh"]
