-- A sandbox's VM can run VMs of its own (nested virtualization). msb fixes it when it makes the
-- VM, so a rebase carries it, and may change it, as it does the resources.
ALTER TABLE sandboxes ADD COLUMN nested_virt INTEGER NOT NULL DEFAULT 0;
ALTER TABLE rebases ADD COLUMN nested_virt INTEGER NOT NULL DEFAULT 0;
