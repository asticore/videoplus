# Built from the finished programs: docker build -f packaging/Dockerfile dist/bin
FROM debian:stable-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates ffmpeg tzdata \
 && rm -rf /var/lib/apt/lists/* && install -d -o 1000 -g 1000 /config
ARG TARGETOS TARGETARCH
COPY --chmod=755 ${TARGETOS}-${TARGETARCH}/videoplus /usr/bin/videoplus
ENV VIDEOPLUS_DATA=/config
USER 1000:1000
VOLUME /config
EXPOSE 8990
ENTRYPOINT ["/usr/bin/videoplus"]
