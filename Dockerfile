FROM ghcr.io/astral-sh/uv:0.12.19 AS uv
FROM python:3.12-slim-bookworm AS build
COPY --from=uv /uv /usr/local/bin/uv
WORKDIR /app
COPY pyproject.toml uv.lock README.md ./
ADD --checksum=sha256:69c1beb8f6072e9dac1dc191b9177ce7c664705b71a5e009a8f1c14cf19b6283 \
    https://github.com/Leseratte10/acsm-calibre-plugin/releases/download/v0.1.1/ACSM_Input_v0.1.1.zip /tmp/acsm.zip
RUN python -m zipfile -e /tmp/acsm.zip /opt/acsm
COPY src ./src
RUN uv sync --locked --no-dev --no-editable

FROM python:3.12-slim-bookworm
WORKDIR /app
COPY --from=build /app/.venv /app/.venv
COPY --from=build /opt/acsm /opt/acsm
ENV PATH="/app/.venv/bin:${PATH}" \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    EBOOK_LIBRARY=/data/library \
    EBOOK_INBOX=/data/inbox \
    EBOOK_ACTIVATION=/run/ebook-manager/activation
RUN mkdir -p /data/library /data/inbox && chown -R 10001:10001 /data
USER 10001:10001
EXPOSE 8080
CMD ["uvicorn", "ebook_manager.app:app", "--host", "0.0.0.0", "--port", "8080"]
