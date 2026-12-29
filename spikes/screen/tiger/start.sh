Xvnc :1 -geometry "${W}x${H}" -depth 24 -rfbport 5901 -SecurityTypes None -FrameRate 60 -AlwaysShared &
exec websockify --web /www 6080 127.0.0.1:5901
