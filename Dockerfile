FROM ghcr.io/astral-sh/uv:0.13.17 AS uv
FROM cgr.dev/chainguard/wolfi-base:latest AS build
COPY --from=uv /uv /usr/local/bin/uv
ENV UV_PYTHON=3.15 UV_PYTHON_INSTALL_DIR=/opt/python
RUN uv python install --no-bin

WORKDIR /app
ADD --checksum=sha256:69c1beb8f6072e9dac1dc191b9177ce7c664705b71a5e009a8f1c14cf19b6283 \
    https://github.com/Leseratte10/acsm-calibre-plugin/releases/download/v0.1.1/ACSM_Input_v0.1.1.zip /tmp/acsm.zip
RUN uv run --no-project --managed-python python -m zipfile -e /tmp/acsm.zip /opt/acsm
COPY pyproject.toml uv.lock README.md ./
COPY src ./src
RUN uv sync --managed-python --locked --no-dev --no-editable
RUN mkdir -p /data/library /data/inbox && \
    rm -rf /opt/python/*/include /opt/python/*/bin/pip* \
           /opt/python/*/lib/python*/ensurepip /opt/python/*/lib/python*/site-packages/pip*

FROM cgr.dev/chainguard/glibc-dynamic:latest
WORKDIR /app
# Keep the absolute interpreter paths used by the virtual environment.
COPY --from=build /opt/python /opt/python
COPY --from=build /app/.venv /app/.venv
COPY --from=build /opt/acsm /opt/acsm
COPY --from=build --chown=10001:10001 /data /data
ENV PATH="/app/.venv/bin:${PATH}" \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    EBOOK_LIBRARY=/data/library \
    EBOOK_INBOX=/data/inbox \
    EBOOK_ACTIVATION=/run/ebook-manager/activation
USER 10001:10001
EXPOSE 8080
CMD ["uvicorn", "ebook_manager.app:app", "--host", "0.0.0.0", "--port", "8080"]
