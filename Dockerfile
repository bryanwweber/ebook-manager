FROM ghcr.io/astral-sh/uv:0.12.19 AS uv
FROM python:3.12-slim-bookworm AS build
COPY --from=uv /uv /usr/local/bin/uv
WORKDIR /app
COPY pyproject.toml uv.lock README.md ./
COPY src ./src
RUN uv sync --locked --extra acsm --no-editable --no-dev

FROM python:3.12-slim-bookworm
WORKDIR /app
COPY --from=build /app/.venv /app/.venv
COPY config.toml /etc/ebook-manager/config.toml
ENV PATH="/app/.venv/bin:${PATH}" EBOOK_MANAGER_CONFIG=/etc/ebook-manager/config.toml PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
USER 10001:10001
HEALTHCHECK --start-period=60s --interval=60s CMD ["ebook-manager", "health"]
ENTRYPOINT ["ebook-manager"]
CMD ["worker"]
