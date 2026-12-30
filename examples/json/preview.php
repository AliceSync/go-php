<?php
declare(strict_types=1);

namespace Messages;

use JsonSerializable;
use InvalidArgumentException;

final class Preview implements JsonSerializable
{
    public function __construct(
        private readonly string $id,
        private readonly string $body,
    ) {}

    public function jsonSerialize(): array
    {
        $length = mb_strlen($this->body, 'UTF-8');
        if ($length === 0 || $length > 2048) {
            throw new InvalidArgumentException('Invalid message length', 1002);
        }

        return [
            'id' => $this->id,
            'length' => $length,
            'preview' => mb_substr($this->body, 0, 12, 'UTF-8'),
            'truncated' => $length > 12,
        ];
    }
}

$message = json_decode($input, depth: 8, flags: JSON_BIGINT_AS_STRING | JSON_THROW_ON_ERROR);
if (!($message instanceof \stdClass)
    || !isset($message->id, $message->body)
    || (!is_int($message->id) && !is_string($message->id))
    || $message->id === '' || strlen((string) $message->id) > 40
    || !is_string($message->body)) {
    throw new InvalidArgumentException('Invalid message', 1001);
}

return json_encode(
    new Preview((string) $message->id, $message->body),
    JSON_UNESCAPED_UNICODE | JSON_UNESCAPED_SLASHES | JSON_THROW_ON_ERROR
);
