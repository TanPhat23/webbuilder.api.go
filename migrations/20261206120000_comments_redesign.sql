-- +goose Up
CREATE TABLE IF NOT EXISTS public."CommentThread" (
    "Id" TEXT NOT NULL,
    "ProjectId" TEXT NOT NULL,
    "PageId" TEXT NOT NULL,
    "AuthorId" TEXT NOT NULL,
    "ElementId" TEXT,
    "ElementLabel" TEXT,
    "AnchorType" TEXT NOT NULL CHECK ("AnchorType" IN ('element', 'page')),
    "X" DOUBLE PRECISION NOT NULL DEFAULT 0,
    "Y" DOUBLE PRECISION NOT NULL DEFAULT 0,
    "OffsetX" DOUBLE PRECISION,
    "OffsetY" DOUBLE PRECISION,
    "AnchorWidth" INTEGER,
    "Resolved" BOOLEAN NOT NULL DEFAULT false,
    "ResolvedBy" TEXT,
    "ResolvedAt" TIMESTAMP(6),
    "LastActivityAt" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "CreatedAt" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "UpdatedAt" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "DeletedAt" TIMESTAMP(6),

    CONSTRAINT "CommentThread_pkey" PRIMARY KEY ("Id"),
    CONSTRAINT "CommentThread_ProjectId_fkey" FOREIGN KEY ("ProjectId") REFERENCES public."Project"("Id") ON DELETE CASCADE ON UPDATE CASCADE,
    CONSTRAINT "CommentThread_PageId_fkey" FOREIGN KEY ("PageId") REFERENCES public."Page"("Id") ON DELETE CASCADE ON UPDATE CASCADE,
    CONSTRAINT "CommentThread_AuthorId_fkey" FOREIGN KEY ("AuthorId") REFERENCES public."User"("Id") ON DELETE CASCADE ON UPDATE CASCADE,
    CONSTRAINT "CommentThread_ResolvedBy_fkey" FOREIGN KEY ("ResolvedBy") REFERENCES public."User"("Id") ON DELETE SET NULL ON UPDATE CASCADE
);

CREATE TABLE IF NOT EXISTS public."CommentMessage" (
    "Id" TEXT NOT NULL,
    "ThreadId" TEXT NOT NULL,
    "AuthorId" TEXT NOT NULL,
    "Content" TEXT NOT NULL,
    "EditedAt" TIMESTAMP(6),
    "CreatedAt" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "UpdatedAt" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "DeletedAt" TIMESTAMP(6),

    CONSTRAINT "CommentMessage_pkey" PRIMARY KEY ("Id"),
    CONSTRAINT "CommentMessage_ThreadId_fkey" FOREIGN KEY ("ThreadId") REFERENCES public."CommentThread"("Id") ON DELETE CASCADE ON UPDATE CASCADE,
    CONSTRAINT "CommentMessage_AuthorId_fkey" FOREIGN KEY ("AuthorId") REFERENCES public."User"("Id") ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS "CommentThread_ProjectId_PageId_Resolved_LastActivityAt_idx"
    ON public."CommentThread" ("ProjectId", "PageId", "Resolved", "LastActivityAt" DESC)
    WHERE "DeletedAt" IS NULL;

CREATE INDEX IF NOT EXISTS "CommentThread_ElementId_idx"
    ON public."CommentThread" ("ElementId")
    WHERE "DeletedAt" IS NULL AND "ElementId" IS NOT NULL;

CREATE INDEX IF NOT EXISTS "CommentMessage_ThreadId_CreatedAt_idx"
    ON public."CommentMessage" ("ThreadId", "CreatedAt" ASC)
    WHERE "DeletedAt" IS NULL;

INSERT INTO public."CommentThread" (
    "Id",
    "ProjectId",
    "PageId",
    "AuthorId",
    "ElementId",
    "ElementLabel",
    "AnchorType",
    "X",
    "Y",
    "OffsetX",
    "OffsetY",
    "AnchorWidth",
    "Resolved",
    "LastActivityAt",
    "CreatedAt",
    "UpdatedAt"
)
SELECT
    ec."Id",
    p."ProjectId",
    p."Id",
    ec."AuthorId",
    ec."ElementId",
    COALESCE(NULLIF(e."Name", ''), e."Type"),
    'element',
    0,
    0,
    0.9,
    0.1,
    NULL,
    ec."Resolved",
    ec."UpdatedAt",
    ec."CreatedAt",
    ec."UpdatedAt"
FROM public."ElementComment" ec
INNER JOIN public."Element" e ON e."Id" = ec."ElementId"
INNER JOIN public."Page" p ON p."Id" = e."PageId"
WHERE ec."DeletedAt" IS NULL
  AND p."DeletedAt" IS NULL
ON CONFLICT ("Id") DO NOTHING;

INSERT INTO public."CommentMessage" (
    "Id",
    "ThreadId",
    "AuthorId",
    "Content",
    "CreatedAt",
    "UpdatedAt"
)
SELECT
    ec."Id" || '-root',
    ec."Id",
    ec."AuthorId",
    ec."Content",
    ec."CreatedAt",
    ec."UpdatedAt"
FROM public."ElementComment" ec
INNER JOIN public."CommentThread" ct ON ct."Id" = ec."Id"
WHERE ec."DeletedAt" IS NULL
ON CONFLICT ("Id") DO NOTHING;

DROP TABLE IF EXISTS public."ElementComment";

-- +goose Down
CREATE TABLE IF NOT EXISTS public."ElementComment" (
    "Id" TEXT NOT NULL,
    "Content" TEXT NOT NULL,
    "AuthorId" TEXT NOT NULL,
    "ElementId" TEXT NOT NULL,
    "CreatedAt" TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "UpdatedAt" TIMESTAMP(6) NOT NULL,
    "DeletedAt" TIMESTAMP(6),
    "Resolved" BOOLEAN NOT NULL DEFAULT false,

    CONSTRAINT "ElementComment_pkey" PRIMARY KEY ("Id"),
    CONSTRAINT "ElementComment_AuthorId_fkey" FOREIGN KEY ("AuthorId") REFERENCES public."User"("Id") ON DELETE CASCADE ON UPDATE CASCADE,
    CONSTRAINT "ElementComment_ElementId_fkey" FOREIGN KEY ("ElementId") REFERENCES public."Element"("Id") ON DELETE CASCADE ON UPDATE CASCADE
);

CREATE INDEX IF NOT EXISTS "ElementComment_AuthorId_idx" ON public."ElementComment"("AuthorId");
CREATE INDEX IF NOT EXISTS "ElementComment_ElementId_idx" ON public."ElementComment"("ElementId");
CREATE INDEX IF NOT EXISTS "ElementComment_Resolved_idx" ON public."ElementComment"("Resolved");
CREATE INDEX IF NOT EXISTS "ElementComment_ElementId_Resolved_idx" ON public."ElementComment"("ElementId", "Resolved");

INSERT INTO public."ElementComment" (
    "Id",
    "Content",
    "AuthorId",
    "ElementId",
    "CreatedAt",
    "UpdatedAt",
    "Resolved"
)
SELECT DISTINCT ON (ct."Id")
    ct."Id",
    cm."Content",
    cm."AuthorId",
    ct."ElementId",
    ct."CreatedAt",
    ct."UpdatedAt",
    ct."Resolved"
FROM public."CommentThread" ct
INNER JOIN public."CommentMessage" cm ON cm."ThreadId" = ct."Id" AND cm."DeletedAt" IS NULL
INNER JOIN public."Element" e ON e."Id" = ct."ElementId"
WHERE ct."DeletedAt" IS NULL
  AND ct."ElementId" IS NOT NULL
ORDER BY ct."Id", cm."CreatedAt" ASC, cm."Id" ASC
ON CONFLICT ("Id") DO NOTHING;

DROP TABLE IF EXISTS public."CommentMessage";
DROP TABLE IF EXISTS public."CommentThread";
