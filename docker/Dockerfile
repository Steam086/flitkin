FROM scratch AS archive
ARG TARGETARCH
ADD dist/flitkin-headless-linux-${TARGETARCH}.tar.gz /package/

FROM scratch
COPY --from=archive --chmod=0555 /package/flitkin /package/flitkind /usr/local/bin/
COPY --from=archive /package/LICENSE /package/NOTICE /usr/share/doc/flitkin/
COPY --from=archive /package/third_party/go-licenses.txt /usr/share/doc/flitkin/third_party/
COPY --from=archive /package/desktop/cmd/flitkind/search-licenses.txt /usr/share/doc/flitkin/desktop/cmd/flitkind/
ENV HOME=/home/flitkin PATH=/usr/local/bin
USER 1000:1000
WORKDIR /home/flitkin
ENTRYPOINT ["/usr/local/bin/flitkind"]
