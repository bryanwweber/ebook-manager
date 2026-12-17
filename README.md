# Ebook Manager

A FastAPI service for reading a private ebook collection through an OPDS 1.2
acquisition feed. Point your reader at `http://localhost:8080/opds`.

## Run locally

```sh
uv sync --locked
uv run uvicorn ebook_manager.app:app --port 8080
```

Put EPUB and PDF files in `data/library` or set `EBOOK_LIBRARY`. The feed
uses file names as titles and includes nested folders. Hidden paths and
symlinks are excluded. Only expose the service to trusted readers since it
has no built-in authentication.

## Development

```sh
uv run ruff check .
uv run ruff format --check .
uv run ty check
uv run zizmor --offline .github/workflows
uv run pytest
uv build
```
