-- Modify "demos" table: who uploaded it from the admin dashboard (#21)
ALTER TABLE "demos" ADD COLUMN "uploaded_by_admin" text NULL, ADD CONSTRAINT "demos_one_uploader" CHECK ((uploaded_by IS NULL) OR (uploaded_by_admin IS NULL)), ADD CONSTRAINT "demos_uploaded_by_admin_fkey" FOREIGN KEY ("uploaded_by_admin") REFERENCES "admins" ("email") ON UPDATE NO ACTION ON DELETE SET NULL;
-- Create index "demos_uploaded_by_admin_idx" to table: "demos"
CREATE INDEX "demos_uploaded_by_admin_idx" ON "demos" ("uploaded_by_admin", "created_at" DESC);
