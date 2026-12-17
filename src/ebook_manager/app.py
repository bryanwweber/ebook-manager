import os
from pathlib import Path
from uuid import UUID

from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import FileResponse, Response

from .opds import FEED_TYPE, books, render


def create_app() -> FastAPI:
    library = Path(os.getenv("EBOOK_LIBRARY", "data/library")).resolve()
    app = FastAPI(title="Ebook Manager")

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
