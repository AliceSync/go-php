<?php
declare(strict_types=1);

use Editorial\State;

require_once 'state.php';

function review(array $data): array
{
    $state = State::tryFrom($data['start']);
    if ($state === null) {
        return ['error' => 'unknown_state'];
    }

    $errors = [];
    $trace = [];
    foreach ($data['events'] as $event) {
        try {
            $state = $state->apply($event);
        } catch (Exception $e) {
            $errors[] = $e->getMessage();
        } finally {
            $trace[] = $state->value;
        }
    }

    return ['final' => $state->value, 'trace' => $trace, 'errors' => $errors];
}

return review($data);
