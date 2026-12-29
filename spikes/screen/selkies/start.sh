Xvfb :1 -screen 0 "${W}x${H}x24" -nolisten tcp -ac +extension RANDR +extension DAMAGE +extension XFIXES +extension XTEST &
export DISPLAY=:1
until [ -S /tmp/.X11-unix/X1 ]; do sleep 0.2; done
exec selkies --port=6080 --public --enable-basic-auth=false --enable-resize=false --audio-enabled=false --allowed-origins='*' $EXTRA
