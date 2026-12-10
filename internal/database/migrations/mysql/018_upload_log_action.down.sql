DELETE FROM upload_logs WHERE action <> 'upload';
ALTER TABLE upload_logs DROP COLUMN action;
