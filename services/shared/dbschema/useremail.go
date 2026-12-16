package dbschema

// UserEmail agrega a cada usuario su correo, cifrado, con su huella para
// buscarlo sin descifrarlo. Lo registra quien administra al usuario y es a
// donde la mesa de ayuda le avisa de sus casos: así nadie puede pedir que los
// avisos de una cédula lleguen a otra dirección.
//
//   - El correo y su huella van juntos: los dos o ninguno. Los usuarios
//     creados antes del cambio (y el primer Administrador) pueden no tenerlo.
//   - Un correo pertenece a un solo usuario: una cuenta por persona.
var UserEmail = Step{
	Name: "correo de los usuarios",
	SQL: `DO $$
BEGIN
  PERFORM pg_advisory_xact_lock(hashtextextended('tipificador:schema', 0));
  PERFORM set_config('lock_timeout', '5s', true);
  ALTER TABLE users
    ADD COLUMN IF NOT EXISTS email      TEXT,
    ADD COLUMN IF NOT EXISTS email_hash TEXT;
  IF NOT EXISTS (
    SELECT 1 FROM pg_constraint
     WHERE conname = 'users_email_chk' AND conrelid = 'users'::regclass) THEN
    ALTER TABLE users ADD CONSTRAINT users_email_chk CHECK (
      (email IS NULL AND email_hash IS NULL)
      OR (email IS NOT NULL AND email_hash IS NOT NULL
          AND email ~ '^enc:v1:[A-Za-z0-9_-]{24,}$' AND email_hash ~ '^[0-9a-f]{32}$'));
  END IF;
  CREATE UNIQUE INDEX IF NOT EXISTS users_email_hash_key
    ON users (email_hash) WHERE email_hash IS NOT NULL;
END
$$`,
	Done: `SELECT to_regclass('users_email_hash_key') IS NOT NULL
	          AND EXISTS (
	                SELECT 1 FROM pg_constraint
	                 WHERE conname = 'users_email_chk' AND conrelid = 'users'::regclass)`,
}
