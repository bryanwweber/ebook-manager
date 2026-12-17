FROM ghcr.io/astral-sh/uv:0.12.19 AS uv
FROM python:3.12-slim-bookworm AS build
COPY --from=uv /uv /usr/local/bin/uv
WORKDIR /app
COPY pyproject.toml uv.lock README.md ./
COPY src ./src
RUN uv sync --locked --no-dev --no-editable

FROM python:3.12-slim-bookworm
WORKDIR /app
COPY --from=build /app/.venv /app/.venv
ENV PATH="/app/.venv/bin:${PATH}" \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    EBOOK_LIBRARY=/data/library
RUN mkdir -p /data/library && chown -R 10001:10001 /data
USER 10001:10001
EXPOSE 8080
CMD ["uvicorn", "ebook_manager.app:app", "--host", "0.0.0.0", "--port", "8080"]
