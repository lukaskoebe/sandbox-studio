FROM bench-common
RUN dpkg-query -W | sort > /before; du -sxk / | cut -f1 > /before.kb
RUN apt-get install -y --no-install-recommends tigervnc-standalone-server
RUN du -sxk / | cut -f1 > /after.kb; dpkg-query -W | sort > /after
RUN apt-get install -y --no-install-recommends websockify \
 && curl -fsSL https://registry.npmjs.org/@novnc/novnc/-/novnc-1.7.0.tgz -o /tmp/n.tgz \
 && mkdir -p /www && tar -xzf /tmp/n.tgz -C /www --strip-components=1
COPY tiger/index.html /www/index.html
COPY tiger/start.sh /start.sh
CMD ["bash", "/start.sh"]
