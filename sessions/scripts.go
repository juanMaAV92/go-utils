package sessions

import goredis "github.com/redis/go-redis/v9"

// A session is a hash with its user, data, start (microseconds) and end (milliseconds,
// the limit that Touch cannot pass). The index of a user is a sorted set of public ids
// by when each one expires. They use the clock of Redis, so those of the instances of a
// service do not matter.
//
// A session is good only while it is in the index of its user. Redis may lose an index
// to free memory, and then RevokeAll would not find the session: it is better to close
// it than to have one that cannot be closed.

// createScript. KEYS: session, index. ARGV: public id, user, data, idle time and life in
// milliseconds, maximum of sessions or 0, and what goes before the id of a session.
var createScript = goredis.NewScript(`
local time = redis.call('TIME')
local micro = time[1] * 1000000 + time[2]
local now = math.floor(micro / 1000)
local expires = now + math.min(ARGV[4], ARGV[5])
redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now)
redis.call('HSET', KEYS[1], 'user', ARGV[2], 'data', ARGV[3],
	'start', string.format('%.0f', micro), 'end', string.format('%.0f', now + ARGV[5]))
redis.call('PEXPIREAT', KEYS[1], string.format('%.0f', expires))
redis.call('ZADD', KEYS[2], expires, ARGV[1])
if redis.call('PTTL', KEYS[2]) < tonumber(ARGV[5]) then redis.call('PEXPIRE', KEYS[2], ARGV[5]) end

local max = tonumber(ARGV[6])
if max > 0 and redis.call('ZCARD', KEYS[2]) > max then
	local open = {}
	for _, id in ipairs(redis.call('ZRANGE', KEYS[2], 0, -1)) do
		local start = redis.call('HGET', ARGV[7] .. id, 'start')
		if start then open[#open + 1] = {id, tonumber(start)} else redis.call('ZREM', KEYS[2], id) end
	end
	table.sort(open, function(a, b) return a[2] < b[2] end)
	for i = 1, #open - max do
		redis.call('DEL', ARGV[7] .. open[i][1])
		redis.call('ZREM', KEYS[2], open[i][1])
	end
end
return 1
`)

// getScript. KEYS: session. ARGV: public id and what goes before the name of a user in
// an index.
var getScript = goredis.NewScript(`
local s = redis.call('HMGET', KEYS[1], 'user', 'data', 'start')
if not s[1] then return false end
local expires = redis.call('ZSCORE', ARGV[2] .. s[1], ARGV[1])
if not expires then return false end
return {ARGV[1], s[1], s[2], s[3], string.format('%.0f', expires)}
`)

// touchScript. KEYS: session. ARGV: as in getScript, and the idle time.
var touchScript = goredis.NewScript(`
local s = redis.call('HMGET', KEYS[1], 'user', 'end')
if not s[1] then return 0 end
local index = ARGV[2] .. s[1]
if not redis.call('ZSCORE', index, ARGV[1]) then return 0 end
local time = redis.call('TIME')
local now = time[1] * 1000 + math.floor(time[2] / 1000)
local expires = string.format('%.0f', math.min(now + ARGV[3], tonumber(s[2])))
redis.call('PEXPIREAT', KEYS[1], expires)
redis.call('ZADD', index, expires, ARGV[1])
redis.call('ZREMRANGEBYSCORE', index, '-inf', now)
return 1
`)

// revokeScript. KEYS and ARGV as in getScript.
var revokeScript = goredis.NewScript(`
local user = redis.call('HGET', KEYS[1], 'user')
if user then
	redis.call('DEL', KEYS[1])
	redis.call('ZREM', ARGV[2] .. user, ARGV[1])
end
return 1
`)

// listScript. KEYS: index. ARGV: what goes before the id of a session. It returns the
// fields of getScript for each one.
var listScript = goredis.NewScript(`
local time = redis.call('TIME')
local now = time[1] * 1000 + math.floor(time[2] / 1000)
local ids = redis.call('ZRANGEBYSCORE', KEYS[1], '(' .. string.format('%.0f', now), '+inf', 'WITHSCORES')
local out = {}
for i = 1, #ids, 2 do
	local s = redis.call('HMGET', ARGV[1] .. ids[i], 'user', 'data', 'start')
	if s[1] then out[#out + 1] = {ids[i], s[1], s[2], s[3], string.format('%.0f', ids[i + 1])} end
end
return out
`)

// revokeListedScript returns 1 if it closed the session. KEYS: session, index. ARGV:
// public id and user.
var revokeListedScript = goredis.NewScript(`
if redis.call('HGET', KEYS[1], 'user') ~= ARGV[2] then return 0 end
redis.call('DEL', KEYS[1])
return redis.call('ZREM', KEYS[2], ARGV[1])
`)

// revokeAllScript returns how many it closed. KEYS: index. ARGV: what goes before the id
// of a session.
var revokeAllScript = goredis.NewScript(`
local n = 0
for _, id in ipairs(redis.call('ZRANGE', KEYS[1], 0, -1)) do n = n + redis.call('DEL', ARGV[1] .. id) end
redis.call('DEL', KEYS[1])
return n
`)
