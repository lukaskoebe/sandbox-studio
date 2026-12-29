FROM bench-common
RUN dpkg-query -W | sort > /before; du -sxk / | cut -f1 > /before.kb
RUN curl -fsSL -o /tmp/s.deb https://github.com/selkies-project/selkies/releases/download/2.3.2/selkies-2.3.2-amd64.deb \
 && echo "8bd577cce6e3f418166fb667789e2b03920c581ec9050a4d1ab48c7ac413ed71  /tmp/s.deb" | sha256sum -c \
 && apt-get install -y --no-install-recommends /tmp/s.deb xvfb && rm /tmp/s.deb
RUN du -sxk / | cut -f1 > /after.kb; dpkg-query -W | sort > /after
COPY selkies/start.sh /start.sh
CMD ["bash", "/start.sh"]
