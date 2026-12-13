# Ebook Manager

Use uv to manage the Python project. Run `uv sync --locked` for development and
`uv build` to build the package. The workflow instructions that ship with the
CLI live in [src/ebook_manager/AGENTS.md](src/ebook_manager/AGENTS.md).

Keep site-specific paths and metadata conventions in the operator's configuration.
Keep activation and deployment credentials outside this repository and container image.
