-- 回滚顺序：先删遥测（写入量大、无外键但语义上依附设备），再删绑定表。
DROP TABLE IF EXISTS device_telemetry;
DROP TABLE IF EXISTS user_devices;
