DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM login_accounts WHERE protected_until > CURRENT_TIMESTAMP) THEN
        RAISE EXCEPTION 'Cannot downgrade while account protection is active';
    END IF;
END $$;
ALTER TABLE login_accounts DROP COLUMN protected_until;
