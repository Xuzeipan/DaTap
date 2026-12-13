use super::{key_id, Input};
use rdev::{Button, EventType, Key};
use std::time::{Duration, Instant};

#[derive(Default)]
pub(super) struct PetFilter {
    down: Vec<(Key, Instant)>,
}

impl PetFilter {
    pub(super) fn route(
        &mut self,
        event: EventType,
        active: bool,
        now: Instant,
        mut pet: impl FnMut(Input),
    ) {
        if let EventType::KeyRelease(key) = event {
            self.down.retain(|(k, _)| *k != key);
            if active {
                pet(Input::KeyUp(key_id(key)));
            }
            return;
        }
        if !active {
            return;
        }
        match event {
            EventType::KeyPress(key) => {
                // 宠物动画容错，漏掉松开时在下次按键清理过期记录。
                self.down.retain(|(k, t)| {
                    let keep = now.duration_since(*t) < Duration::from_secs(3);
                    if !keep {
                        pet(Input::KeyUp(key_id(*k)));
                    }
                    keep
                });
                if self.down.iter().any(|(k, _)| *k == key) {
                    return;
                }
                if self.down.len() >= 16 {
                    for (k, _) in self.down.drain(..) {
                        pet(Input::KeyUp(key_id(k)));
                    }
                }
                self.down.push((key, now));
                pet(Input::KeyDown(key_id(key)));
            }
            EventType::MouseMove { x, y } => pet(Input::Move(x, y)),
            EventType::ButtonPress(b) | EventType::ButtonRelease(b) => {
                let button = match b {
                    Button::Left => "left",
                    Button::Right => "right",
                    _ => "other",
                };
                pet(Input::MouseBtn(
                    button,
                    matches!(event, EventType::ButtonPress(_)),
                ));
            }
            EventType::Wheel { .. } | EventType::KeyRelease(_) => {}
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use EventType::*;

    #[test]
    fn inactive_pet_emits_no_animation() {
        let mut filter = PetFilter::default();
        let events = [
            KeyPress(Key::KeyA),
            KeyRelease(Key::KeyA),
            MouseMove { x: 1., y: 2. },
            ButtonPress(Button::Left),
            ButtonRelease(Button::Left),
            Wheel {
                delta_x: -1,
                delta_y: 2,
            },
        ];
        for event in events {
            filter.route(event, false, Instant::now(), |_| panic!());
        }
    }

    #[test]
    fn only_pet_suppresses_repeats_and_recovers_missing_releases() {
        let mut filter = PetFilter::default();
        let mut pet = vec![];
        let start = Instant::now();
        let press = KeyPress(Key::KeyA);
        for (t, active, event) in [
            (0, true, press),
            (1, true, press),
            (3, true, press),
            (4, false, KeyRelease(Key::KeyA)),
            (5, true, press),
        ] {
            filter.route(event, active, start + Duration::from_secs(t), |e| {
                pet.push(e)
            });
        }
        assert!(matches!(
            pet.as_slice(),
            [
                Input::KeyDown("KeyA"),
                Input::KeyUp("KeyA"),
                Input::KeyDown("KeyA"),
                Input::KeyDown("KeyA")
            ]
        ));
    }
}
