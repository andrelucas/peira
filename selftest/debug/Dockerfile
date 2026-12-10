FROM ubuntu:26.04 AS build
RUN apt-get update && apt-get install -y --no-install-recommends g++ rustc \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY worker.cpp worker.rs ./
RUN g++ -g -O0 worker.cpp -o /native-cpp \
    && rustc --edition=2021 --test -g worker.rs -o /native-rust

FROM ubuntu:26.04
RUN apt-get update && apt-get install -y --no-install-recommends lldb \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /native-cpp /native-rust /usr/local/bin/
COPY --chmod=0755 start-lldb /usr/local/bin/start-lldb
