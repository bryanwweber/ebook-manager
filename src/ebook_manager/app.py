import asyncio
import math
import os
from contextlib import asynccontextmanager
from pathlib import Path
from threading import Event, Thread
from uuid import UUID

from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import FileResponse, Response

from .inbox import Inbox
from .opds import FEED_TYPE, books, render


def create_app() -> FastAPI:
    library = Path(os.getenv("EBOOK_LIBRARY", "data/library")).resolve()
    folder = Path(os.getenv("EBOOK_INBOX", "data/inbox")).resolve()
    plugin = Path(os.getenv("EBOOK_PLUGIN", "/opt/acsm")).resolve()
    activation = (
        Path(os.getenv("EBOOK_ACTIVATION", "~/.config/ebook-manager/activation"))
        .expanduser()
        .resolve()
    )
    interval = float(os.getenv("EBOOK_POLL_SECONDS", "5"))
    if not math.isfinite(interval) or interval <= 0:
        raise ValueError("EBOOK_POLL_SECONDS must be positive and finite")

    @asynccontextmanager
    async def lifespan(_: FastAPI):
        library.mkdir(parents=True, exist_ok=True)
        folder.mkdir(parents=True, exist_ok=True)
        inbox = Inbox(folder, library, plugin, activation)
        stop = Event()
        watcher = Thread(target=inbox.watch, args=(stop, interval), daemon=True)
        watcher.start()
        try:
            yield
        finally:
            stop.set()
            await asyncio.to_thread(watcher.join)

    app = FastAPI(title="Ebook Manager", lifespan=lifespan)

    @app.get("/opds")
    def feed(request: Request) -> Response:
        return Response(render(library, request), media_type=FEED_TYPE)

    @app.get("/books/{book_id}")
    def download(book_id: UUID) -> FileResponse:
        for book in books(library):
            if book.id == book_id:
                return FileResponse(
                    book.path, media_type=book.media_type, filename=book.path.name
                )
        raise HTTPException(status_code=404, detail="Book not found")

    return app


app = create_app()
