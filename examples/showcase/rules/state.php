<?php
declare(strict_types=1);

namespace Editorial;

enum State: string
{
    case Draft = 'draft';
    case Pending = 'pending';
    case Published = 'published';

    public function apply(string $event): self
    {
        return match (true) {
            $this === self::Draft && $event === 'submit' => self::Pending,
            $this === self::Pending && $event === 'approve' => self::Published,
            $this === self::Pending && $event === 'reject' => self::Draft,
            $this === self::Published && $event === 'recall' => self::Draft,
            default => throw new \Exception($this->value . '/' . $event),
        };
    }
}
