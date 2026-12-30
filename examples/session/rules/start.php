<?php
declare(strict_types=1);

namespace App;

use Billing\{Ledger, Tier};

return new Ledger(Tier::from($input));
