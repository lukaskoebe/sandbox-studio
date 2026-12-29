exec "$(command -v Xkasmvnc || command -v Xvnc)" :1 -geometry "${W}x${H}" -depth 24 -websocketPort 6080 -interface 0.0.0.0 \
  -httpd /usr/share/kasmvnc/www -SecurityTypes None -disableBasicAuth -FrameRate 60 -AlwaysShared $EXTRA
